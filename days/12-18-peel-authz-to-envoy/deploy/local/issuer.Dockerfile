FROM golang:1.26.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /issuer ./cmd/issuer

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /issuer /issuer
ENTRYPOINT ["/issuer"]
