FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -buildvcs=false -o /out/search-stat ./cmd/search-stat

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/search-stat /search-stat
USER 65532:65532
ENTRYPOINT ["/search-stat"]
