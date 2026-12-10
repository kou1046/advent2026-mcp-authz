package main

// ../../api/openapi.yaml を single source of truth にして、型とサーバーインターフェースを生成する。
// スキーマを変えたら `go generate ./cmd/pdp` で pdp.gen.go を作り直す（手で編集しない）。
//
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.4.1 -config cfg.yaml ../../api/openapi.yaml
