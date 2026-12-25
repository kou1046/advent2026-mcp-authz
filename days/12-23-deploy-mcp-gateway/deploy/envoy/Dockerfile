# MCP gateway 前段の Envoy。設定は起動時に envsubst で注入する（envoy.yaml.tmpl → /etc/envoy/envoy.yaml）。
FROM envoyproxy/envoy:v1.31-latest

# envsubst（gettext-base）を入れる。Envoy の公式イメージは Ubuntu ベース。
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends gettext-base \
 && rm -rf /var/lib/apt/lists/*

COPY envoy.yaml.tmpl /etc/envoy/envoy.yaml.tmpl
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

EXPOSE 10000 9901
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
