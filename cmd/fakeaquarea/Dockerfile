FROM golang:1.27.4 AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY cmd/fakeaquarea ./cmd/fakeaquarea
COPY internal/fake ./internal/fake
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /fakeaquarea ./cmd/fakeaquarea

# Digest checked on 2026-11-16; refresh it deliberately, never float the tag.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /fakeaquarea /fakeaquarea
EXPOSE 8080
USER nonroot
ENTRYPOINT ["/fakeaquarea"]
