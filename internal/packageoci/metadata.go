package packageoci

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	spec "github.com/opencontainers/image-spec/specs-go/v1"
)

const MetadataMediaType = "application/vnd.ocipkg.package-metadata.v1+json"
const MaxMetadataBytes = 16 << 20

type Metadata struct {
	APT       string `json:"apt,omitempty"`
	Primary   string `json:"primary,omitempty"`
	Filelists string `json:"filelists,omitempty"`
	Other     string `json:"other,omitempty"`
}

type PackageInfo struct {
	Identity     string
	Architecture string
}

// RelativePath is shared by the publishing tools, the index and the HTTP route.
func RelativePath(format string, layer spec.Descriptor) string {
	name := path.Join(layer.Digest.Encoded(), layer.Annotations[spec.AnnotationTitle])
	if format == "apt" {
		return path.Join("pool", "main", name)
	}
	return path.Join("Packages", name)
}

func (meta Metadata) Validate(format string, layer spec.Descriptor) (PackageInfo, error) {
	switch format {
	case "apt":
		fields := make(map[string]string)
		for _, line := range strings.Split(strings.TrimRight(meta.APT, "\n"), "\n") {
			if line == "" || strings.ContainsAny(line, "\r\x00") {
				return PackageInfo{}, errors.New("expected exactly one Debian control paragraph")
			}
			if line[0] == ' ' || line[0] == '\t' {
				continue
			}
			name, value, ok := strings.Cut(line, ":")
			if !ok {
				return PackageInfo{}, errors.New("invalid Debian control field")
			}
			name = strings.ToLower(name)
			if _, duplicate := fields[name]; duplicate {
				return PackageInfo{}, fmt.Errorf("duplicate Debian control field %s", name)
			}
			fields[name] = strings.TrimSpace(value)
		}
		if fields["filename"] != RelativePath(format, layer) ||
			fields["sha256"] != layer.Digest.Encoded() || fields["size"] != strconv.FormatInt(layer.Size, 10) ||
			fields["package"] == "" || fields["version"] == "" || fields["architecture"] == "" {
			return PackageInfo{}, errors.New("Debian index entry does not match the package descriptor")
		}
		return PackageInfo{fields["package"] + " " + fields["version"] + " " + fields["architecture"], fields["architecture"]}, nil
	case "rpm":
		var primary primaryRecord
		if err := decodePackage(meta.Primary, &primary); err != nil {
			return PackageInfo{}, err
		}
		if primary.Location.Href != RelativePath(format, layer) ||
			primary.Checksum.Type != "sha256" || primary.Checksum.Value != layer.Digest.Encoded() ||
			primary.Size.Bytes != layer.Size || primary.Name == "" || primary.Arch == "" ||
			primary.Version.Version == "" || primary.Version.Release == "" {
			return PackageInfo{}, errors.New("RPM primary record does not match the package descriptor")
		}
		for _, fragment := range []string{meta.Filelists, meta.Other} {
			var other relatedRecord
			if err := decodePackage(fragment, &other); err != nil {
				return PackageInfo{}, err
			}
			if other.ID != primary.Checksum.Value || other.Name != primary.Name ||
				other.Arch != primary.Arch || other.Version != primary.Version {
				return PackageInfo{}, errors.New("RPM filelists or changelog belongs to a different package")
			}
		}
		identity := fmt.Sprintf("%s %s:%s-%s %s", primary.Name, primary.Version.Epoch,
			primary.Version.Version, primary.Version.Release, primary.Arch)
		return PackageInfo{identity, primary.Arch}, nil
	default:
		return PackageInfo{}, fmt.Errorf("unknown package format %q", format)
	}
}

type rpmVersion struct {
	Epoch   string `xml:"epoch,attr"`
	Version string `xml:"ver,attr"`
	Release string `xml:"rel,attr"`
}

type primaryRecord struct {
	Name     string     `xml:"name"`
	Arch     string     `xml:"arch"`
	Version  rpmVersion `xml:"version"`
	Location struct {
		Href string `xml:"href,attr"`
	} `xml:"location"`
	Checksum struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"checksum"`
	Size struct {
		Bytes int64 `xml:"package,attr"`
	} `xml:"size"`
}

type relatedRecord struct {
	ID      string     `xml:"pkgid,attr"`
	Name    string     `xml:"name,attr"`
	Arch    string     `xml:"arch,attr"`
	Version rpmVersion `xml:"version"`
}

func decodePackage(raw string, entry any) error {
	dec := xml.NewDecoder(strings.NewReader(strings.TrimSpace(raw)))
	token, err := dec.Token()
	start, ok := token.(xml.StartElement)
	if err != nil || !ok || start.Name.Local != "package" {
		return errors.New("expected an RPM package XML fragment")
	}
	if err := dec.DecodeElement(entry, &start); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after RPM package")
	}
	return nil
}

func extractMetadata(ctx context.Context, file io.Reader, format string, layer spec.Descriptor) (Metadata, error) {
	root, err := os.MkdirTemp("", "ocipkg-metadata-*")
	if err != nil {
		return Metadata{}, err
	}
	defer os.RemoveAll(root)
	relative := RelativePath(format, layer)
	target := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return Metadata{}, err
	}
	copyFile, err := os.Create(target)
	if err != nil {
		return Metadata{}, err
	}
	size, copyErr := io.Copy(copyFile, io.LimitReader(file, layer.Size+1))
	if err := errors.Join(copyErr, copyFile.Close()); err != nil {
		return Metadata{}, err
	}
	if size != layer.Size {
		return Metadata{}, errors.New("package size changed while extracting metadata")
	}
	if format == "apt" {
		raw, err := run(ctx, root, "apt-ftparchive", "packages", "pool")
		return Metadata{APT: string(raw)}, err
	}
	signature, err := run(ctx, root, "rpmkeys", "--checksig", relative)
	if err != nil {
		return Metadata{}, err
	}
	if !strings.HasSuffix(strings.TrimSpace(string(signature)), "signatures OK") {
		return Metadata{}, errors.New("RPM lacks a verified signature")
	}
	// Keep the generated primary record stable when republishing the same bytes.
	stamp := time.Unix(1, 0)
	if err := os.Chtimes(target, stamp, stamp); err != nil {
		return Metadata{}, err
	}
	if _, err := run(ctx, root, "createrepo_c", "--workers", "1", "--no-database",
		"--simple-md-filenames", "--compress-type", "gz", "--checksum", "sha256", "."); err != nil {
		return Metadata{}, err
	}
	var meta Metadata
	for _, entry := range []struct {
		name string
		out  *string
	}{{"primary", &meta.Primary}, {"filelists", &meta.Filelists}, {"other", &meta.Other}} {
		*entry.out, err = readFragment(filepath.Join(root, "repodata", entry.name+".xml.gz"))
		if err != nil {
			return Metadata{}, err
		}
	}
	return meta, nil
}

func run(ctx context.Context, dir, tool string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", tool, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func readFragment(filename string) (string, error) {
	file, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, MaxMetadataBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxMetadataBytes {
		return "", errors.New("native package metadata is too large")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		begin := decoder.InputOffset()
		t, err := decoder.Token()
		if err != nil {
			return "", err
		}
		if start, ok := t.(xml.StartElement); ok && start.Name.Local == "package" {
			if err := decoder.Skip(); err != nil {
				return "", err
			}
			return string(data[begin:decoder.InputOffset()]), nil
		}
	}
}
