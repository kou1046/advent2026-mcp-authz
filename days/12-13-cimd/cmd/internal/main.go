// 内部サービス。docker network の中だけにいて、外からは直接叩けない。
// SSRF の的。本番ならクラウドのメタデータ（169.254.169.254）や社内 API のつもり。
// 誰が来たか（＝認可サーバーが代わりに取りに来たか）が分かるよう、受けたリクエストを全部ログに出す。
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
)

func main() {
	addr := ":9100"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	// 内部にしか置いていない「秘密」。本番なら IAM の一時認証情報など。
	secret := `{"AccessKeyId":"ASIA-INTERNAL-ONLY","SecretAccessKey":"s3cr3t-never-leaves-the-vpc","Token":"..."}`

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 誰が取りに来たかを目立たせる。認可サーバーが代わりに来ていれば、ここに出る。
		log.Printf("★ 内部サービスにリクエストが届いた: %s %s  from=%s  UA=%q",
			r.Method, r.URL.Path, r.RemoteAddr, r.UserAgent())
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, secret)
	})

	log.Printf("内部サービスを %s で起動（docker network の中だけ）", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
