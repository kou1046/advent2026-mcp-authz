// Package obs は、各サービス共通の可観測性（OpenTelemetry）のセットアップ。
//
// OTLP/HTTP で trace を OTel コレクター（既定 http://collector:4318）へ送る。
// 各サービスは起動時に Setup を呼び、返ってきた shutdown を defer する。
// span を張るときは Tracer() でトレーサーを取る。
package obs

import (
	"context"
	"net/http"
	"os"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

// defaultEndpoint は、OTEL_EXPORTER_OTLP_ENDPOINT が無いときの送り先。
const defaultEndpoint = "http://collector:4318"

// Setup は、サービス名つきの TracerProvider をグローバルに登録し、OTLP/HTTP の
// エクスポーターを立てる。返り値の shutdown は、終了時に残った span を流し切る。
//
// 送り先は env OTEL_EXPORTER_OTLP_ENDPOINT（例 http://collector:4318）。
// ラボ用に insecure（平文 HTTP）で送る。失敗しても起動自体は止めず、呼び手が握る。
func Setup(ctx context.Context, serviceName string) (func(context.Context) error, error) {
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if endpoint == "" {
		endpoint = defaultEndpoint
	}

	// otlptracehttp は endpoint を "host:port" で受ける。スキーム付き URL を剥がして渡す。
	opts := []otlptracehttp.Option{otlptracehttp.WithInsecure()}
	host := endpoint
	if u := stripScheme(endpoint); u != "" {
		host = u
	}
	opts = append(opts, otlptracehttp.WithEndpoint(host))

	exporter, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, err
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceName(serviceName),
		),
	)
	if err != nil {
		return nil, err
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter, sdktrace.WithBatchTimeout(5*time.Second)),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(tp)

	// W3C traceparent を extract / inject できるようにグローバル伝播器を登録する。
	// これが無いと、各サービスが受け取った trace 文脈を継がず、毎回新しい root トレースを
	// 立ててしまい、Honeycomb で 1 本に繋がらない（PEP→PDP→交換→MCP がバラバラになる）。
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	return tp.Shutdown, nil
}

// Extract は、受信 HTTP リクエストのヘッダ（traceparent）から trace 文脈を取り出し、
// それを載せた context を返す。各ハンドラはこの context から span を張ることで、
// 上流（Envoy や集約サーバー）のトレースの続きになる。
func Extract(r *http.Request) context.Context {
	return otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
}

// Inject は、下流へ出す HTTP リクエストのヘッダに現在の trace 文脈（traceparent）を書き込む。
// これで下流サービスが Extract したときに同じトレースの続きになる。
func Inject(ctx context.Context, r *http.Request) {
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(r.Header))
}

// Tracer は、このリポジトリ共通の名前でトレーサーを返す。
func Tracer() trace.Tracer {
	return otel.Tracer("github.com/kou1046/advent2026-mcp-authz/days/12-23-deploy-mcp-gateway")
}

// stripScheme は、http:// や https:// を取り除いて host:port にする。
func stripScheme(s string) string {
	for _, p := range []string{"http://", "https://"} {
		if len(s) >= len(p) && s[:len(p)] == p {
			return s[len(p):]
		}
	}
	return s
}
