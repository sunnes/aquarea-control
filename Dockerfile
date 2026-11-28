# syntax=docker/dockerfile:1
# Every image is pinned exactly; refresh deliberately, never float a tag.

# Stage 1: build the React UI. VITE_BASE_PATH must equal the app's BASE_PATH.
FROM node:24.21.0-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
ARG VITE_BASE_PATH=/
ENV VITE_BASE_PATH=${VITE_BASE_PATH}
RUN npm run build

# Stage 2: static Go binary with the built UI embedded (web/dist).
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /aquarea-server ./cmd/server

# Stage 3: minimal runtime, non-root. Digest checked on 2026-11-16.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /aquarea-server /aquarea-server
EXPOSE 8080
USER nonroot
ENTRYPOINT ["/aquarea-server"]
