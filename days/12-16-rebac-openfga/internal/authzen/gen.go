// Package authzen は、../../api/openapi.yaml から生成した AuthZEN の型と HTTP client。
// 生成物（authzen.gen.go）なので手で編集しない。スキーマを変えたら `go generate ./internal/authzen`。
//
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.4.1 -config cfg.yaml ../../api/openapi.yaml
package authzen
