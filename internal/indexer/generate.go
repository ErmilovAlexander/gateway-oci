package indexer

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/opencontainers/go-digest"
	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"ocipkg.local/gateway/internal/packageoci"
)

func (i *Index) generate(ctx context.Context, gen *generation) error {
	entries := make([]packageoci.Metadata, 0, len(gen.files))
	for _, tag := range gen.tags {
		if pkg, ok := gen.packages[tag]; ok {
			if _, indexed := gen.files[i.packagePath(pkg.layer)]; indexed {
				entries = append(entries, pkg.meta)
			}
		}
	}
	var err error
	if i.format == "apt" {
		err = i.generateAPT(ctx, gen.root, entries)
	} else {
		err = i.generateRPM(ctx, gen.root, entries)
	}
	if err != nil {
		return err
	}
	return fs.WalkDir(os.DirFS(gen.root), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		return i.addIndexFile(ctx, gen, name, entry)
	})
}

func (i *Index) addIndexFile(ctx context.Context, gen *generation, name string, entry fs.DirEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > i.maxBytes {
		return fmt.Errorf("generated index %q is not a regular file within the configured limit", name)
	}
	filename := filepath.Join(gen.root, filepath.FromSlash(name))
	checksums, err := fileChecksums(filename)
	if err != nil {
		return err
	}
	index := indexFile{path: name, desc: spec.Descriptor{
		MediaType: "application/octet-stream", Digest: checksums.sha256, Size: info.Size(),
	}}
	gen.files[name] = index
	if i.format == "apt" && (path.Base(name) == "Packages" || path.Base(name) == "Packages.gz") {
		gen.files[path.Join(path.Dir(name), "by-hash/SHA256", checksums.sha256.Encoded())] = index
		gen.files[path.Join(path.Dir(name), "by-hash/SHA512", checksums.sha512)] = index
	}
	return nil
}

type checksums struct {
	sha256 digest.Digest
	sha512 string
	size   int64
}

func fileChecksums(filename string) (checksums, error) {
	file, err := os.Open(filename)
	if err != nil {
		return checksums{}, err
	}
	defer file.Close()
	sha256Hash := digest.SHA256.Digester()
	sha512Hash := sha512.New()
	size, err := io.Copy(io.MultiWriter(sha256Hash.Hash(), sha512Hash), file)
	return checksums{sha256Hash.Digest(), hex.EncodeToString(sha512Hash.Sum(nil)), size}, err
}

func (i *Index) generateAPT(ctx context.Context, root string, entries []packageoci.Metadata) error {
	suite := path.Join("dists", i.settings.Distribution)
	indexPath := path.Join("main", "binary-"+i.settings.Architecture, "Packages")
	filename := filepath.Join(root, filepath.FromSlash(path.Join(suite, indexPath)))
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		return err
	}
	if err := writeAPT(ctx, filename, entries); err != nil {
		return err
	}
	uncompressed, err := fileChecksums(filename)
	if err != nil {
		return err
	}
	compressed, err := fileChecksums(filename + ".gz")
	if err != nil {
		return err
	}

	distribution := i.settings.Distribution
	release := path.Join(suite, "Release")
	date := time.Now().UTC().Format(time.RFC1123Z)
	contents := fmt.Sprintf("Origin: OCI Package Gateway\nSuite: %s\nCodename: %s\nDate: %s\nArchitectures: %s\nComponents: main\nAcquire-By-Hash: yes\n",
		distribution, distribution, date, i.settings.Architecture)
	contents += fmt.Sprintf("SHA256:\n %s %d %s\n %s %d %s.gz\nSHA512:\n %s %d %s\n %s %d %s.gz\n",
		uncompressed.sha256.Encoded(), uncompressed.size, indexPath, compressed.sha256.Encoded(), compressed.size, indexPath,
		uncompressed.sha512, uncompressed.size, indexPath, compressed.sha512, compressed.size, indexPath)
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(release)), []byte(contents), 0o600); err != nil {
		return err
	}
	if err := i.sign(ctx, root, path.Join(suite, "InRelease"), "--clearsign", release); err != nil {
		return err
	}
	return i.sign(ctx, root, release+".gpg", "--detach-sign", release)
}

func writeAPT(ctx context.Context, filename string, entries []packageoci.Metadata) error {
	file, err := os.Create(filename)
	if err != nil {
		return err
	}
	compressed, err := os.Create(filename + ".gz")
	if err != nil {
		file.Close()
		return err
	}
	gz := gzip.NewWriter(compressed)
	out := io.MultiWriter(file, gz)
	var writeErr error
	for _, entry := range entries {
		writeErr = ctx.Err()
		if writeErr != nil {
			break
		}
		_, writeErr = io.WriteString(out, strings.TrimRight(entry.APT, "\n")+"\n\n")
		if writeErr != nil {
			break
		}
	}
	return errors.Join(writeErr, gz.Close(), compressed.Close(), file.Close())
}

type repomd struct {
	XMLName  xml.Name  `xml:"http://linux.duke.edu/metadata/repo repomd"`
	Revision int64     `xml:"revision"`
	Data     []rpmData `xml:"data"`
}

type rpmData struct {
	Type         string      `xml:"type,attr"`
	Checksum     rpmChecksum `xml:"checksum"`
	OpenChecksum rpmChecksum `xml:"open-checksum"`
	Location     rpmLocation `xml:"location"`
	Timestamp    int64       `xml:"timestamp"`
	Size         int64       `xml:"size"`
	OpenSize     int64       `xml:"open-size"`
}

type rpmChecksum struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

type rpmLocation struct {
	Href string `xml:"href,attr"`
}

func (i *Index) generateRPM(ctx context.Context, root string, entries []packageoci.Metadata) error {
	distribution := path.Join(i.settings.Distribution, i.settings.Architecture)
	repodata := filepath.Join(root, filepath.FromSlash(distribution), "repodata")
	if err := os.MkdirAll(repodata, 0o700); err != nil {
		return err
	}

	md := repomd{Revision: time.Now().Unix()}
	for _, kind := range []struct {
		name      string
		root      string
		namespace string
		fragment  func(packageoci.Metadata) string
	}{
		{"primary", "metadata", `xmlns="http://linux.duke.edu/metadata/common" xmlns:rpm="http://linux.duke.edu/metadata/rpm"`, func(m packageoci.Metadata) string { return m.Primary }},
		{"filelists", "filelists", `xmlns="http://linux.duke.edu/metadata/filelists"`, func(m packageoci.Metadata) string { return m.Filelists }},
		{"other", "otherdata", `xmlns="http://linux.duke.edu/metadata/other"`, func(m packageoci.Metadata) string { return m.Other }},
	} {
		header := xml.Header + "<" + kind.root + " " + kind.namespace + ` packages="` + strconv.Itoa(len(entries)) + `">` + "\n"
		footer := "</" + kind.root + ">\n"
		data, err := writeRPM(ctx, repodata, kind.name, header, footer, entries, kind.fragment)
		if err != nil {
			return err
		}
		data.Timestamp = md.Revision
		md.Data = append(md.Data, data)
	}
	raw, err := xml.MarshalIndent(md, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repodata, "repomd.xml"), append([]byte(xml.Header), raw...), 0o600); err != nil {
		return err
	}
	name := path.Join(distribution, "repodata/repomd.xml")
	return i.sign(ctx, root, name+".asc", "--detach-sign", name)
}

func writeRPM(ctx context.Context, dir, kind, header, footer string, entries []packageoci.Metadata, fragment func(packageoci.Metadata) string) (rpmData, error) {
	filename := filepath.Join(dir, kind+".xml.gz")
	file, err := os.Create(filename)
	if err != nil {
		return rpmData{}, err
	}
	defer file.Close()
	compressed := digest.SHA256.Digester()
	plain := digest.SHA256.Digester()
	gz := gzip.NewWriter(io.MultiWriter(file, compressed.Hash()))
	out := io.MultiWriter(gz, plain.Hash())
	var size int64
	write := func(s string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.WriteString(out, s)
		size += int64(n)
		return err
	}
	if err := write(header); err != nil {
		return rpmData{}, err
	}
	for _, entry := range entries {
		if err := write(fragment(entry) + "\n"); err != nil {
			return rpmData{}, err
		}
	}
	if err := write(footer); err != nil {
		return rpmData{}, err
	}
	if err := errors.Join(gz.Close(), file.Close()); err != nil {
		return rpmData{}, err
	}
	info, err := os.Stat(filename)
	if err != nil {
		return rpmData{}, err
	}
	name := compressed.Digest().Encoded() + "-" + filepath.Base(filename)
	if err := os.Rename(filename, filepath.Join(dir, name)); err != nil {
		return rpmData{}, err
	}
	return rpmData{
		Type: kind, Size: info.Size(), OpenSize: size, Location: rpmLocation{path.Join("repodata", name)},
		Checksum: rpmChecksum{"sha256", compressed.Digest().Encoded()}, OpenChecksum: rpmChecksum{"sha256", plain.Digest().Encoded()},
	}, nil
}

func (i *Index) sign(ctx context.Context, root, output, mode, input string) error {
	cmd := exec.CommandContext(ctx, "gpg", "--homedir", i.settings.GPGHome, "--batch", "--yes", "--no-tty",
		"--local-user="+i.settings.SigningKey, "--armor", "--output", output, mode, input)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gpg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
