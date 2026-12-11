FROM golang:1.26.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -o /pdp ./cmd/pdp

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /pdp /pdp
# ポリシーを両方とも焼き込む。POLICY_FILE で切り替える（既定は policy.base.yaml）。
COPY cmd/pdp/policy.base.yaml cmd/pdp/policy.yaml /
WORKDIR /
ENTRYPOINT ["/pdp"]
