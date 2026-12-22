FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /out/gateway ./cmd/gateway \
    && CGO_ENABLED=0 go build -trimpath -o /out/ocipkg ./cmd/ocipkg

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/gateway /usr/local/bin/gateway
COPY --from=build /out/ocipkg /usr/local/bin/ocipkg
ENV OCIPKG_LISTEN=:8080
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/gateway"]
