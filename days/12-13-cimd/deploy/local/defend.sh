#!/bin/sh
# 守りをかける。CIMD の許可ドメインを、本物の提供者（claude.ai）だけに締める。
#   - 許可ドメイン：claude.ai のみ（攻撃者のドメインも内部サービスも外す）
#   - http を許さない（https のみ）
# これで、攻撃者の http://attacker/… も、内部の http://internal/… も、condition で弾かれる。
# ただし「知らない相手も受ける」CIMD のうまみは消える（＝Day 12 の Trusted Hosts と同じトレードオフ）。
set -eu
sh "$(dirname "$0")/cimd-policy.sh" '["claude.ai"]' "false" '["https"]'
echo "守りをかけました（CIMD の許可ドメインを claude.ai のみ・https のみに締めた）"
