#!/usr/bin/env bash
# TSL哨兵云 Go 版一键发布：构建 ARM64 二进制 → 更新 version.json → 提交推送分支 → 建 Release 挂资产
# 用法：
#   GH_TB_TOKEN=xxx ./scripts/release.sh 3.2.268 beta "本次更新说明"
#   GH_TB_TOKEN=xxx ./scripts/release.sh 3.2.268 stable "本次更新说明"
set -euo pipefail

VER="${1:?用法: release.sh <version> <beta|stable> <notes>}"
CH="${2:?渠道必须是 beta 或 stable}"
NOTES="${3:-}"

case "$CH" in
  beta)   BRANCH=beta;  TAG="v${VER}-beta"; PRE=true ;;
  stable) BRANCH=main;  TAG="v${VER}";      PRE=false ;;
  *) echo "渠道只能是 beta 或 stable" >&2; exit 2 ;;
esac

REPO="${TSF_OTA_REPO:-chyou38/tslsentry-go}"
TOKEN="${GH_TB_TOKEN:-}"
[ -n "$TOKEN" ] || { echo "缺少 GH_TB_TOKEN" >&2; exit 2; }

cd "$(dirname "$0")/.."
export PATH="$HOME/go/bin:$PATH" GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" GOTOOLCHAIN=auto

echo "== 切到 $BRANCH"
git checkout -q "$BRANCH"
git pull -q --ff-only origin "$BRANCH"

echo "== 构建 ARM64"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '-s -w' -o bin/tslsentryd-arm64 ./cmd/tslsentryd
SHA=$(sha256sum bin/tslsentryd-arm64 | cut -d' ' -f1)
SIZE=$(stat -c%s bin/tslsentryd-arm64)

python3 - "$VER" "$SHA" "$SIZE" "$NOTES" <<'PY'
import json, sys, datetime
ver, sha, size, notes = sys.argv[1:5]
p = 'version.json'
d = json.load(open(p))
old = d.get('notes') or []
d['version'] = ver
d['sha256'] = sha
d['size'] = int(size)
d['date'] = datetime.date.today().isoformat()
if notes:
    d['notes'] = [notes] + [n for n in old if n != notes][:7]
open(p, 'w').write(json.dumps(d, ensure_ascii=False, indent=2) + '\n')
PY

echo "== 提交并推送 $BRANCH"
git add version.json bin/tslsentryd-arm64 2>/dev/null || git add version.json
git commit -q -m "chore: 发布 v${VER}（${CH}）${NOTES:+ - $NOTES}"
git push -q origin "$BRANCH"

echo "== 创建 Release $TAG"
BODY=$(python3 -c 'import json,sys;d=json.load(open("version.json"));print("\n".join("- "+n for n in d.get("notes",[])[:8]) or "- 常规更新")')
PAYLOAD=$(python3 - "$TAG" "$VER" "$CH" "$PRE" "$BODY" <<'PY'
import json, sys
tag, ver, ch, pre, body = sys.argv[1:6]
print(json.dumps({"tag_name": tag, "name": f"TSL哨兵云 Go 版 {ver}（{'测试版' if ch=='beta' else '稳定版'}）",
                  "body": body, "prerelease": pre == "true"}, ensure_ascii=False))
PY
)
REL=$(curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Accept: application/vnd.github+json' \
  -d "$PAYLOAD" "https://api.github.com/repos/${REPO}/releases")
ID=$(echo "$REL" | python3 -c 'import json,sys;print(json.load(sys.stdin).get("id",""))')
[ -n "$ID" ] || { echo "$REL" >&2; exit 1; }

curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/octet-stream' \
  --data-binary @bin/tslsentryd-arm64 \
  "https://uploads.github.com/repos/${REPO}/releases/${ID}/assets?name=tslsentryd-arm64" -o /tmp/ota-asset.json
python3 -c 'import json;d=json.load(open("/tmp/ota-asset.json"));print("资产:",d.get("name"),d.get("size"),d.get("state"))'

echo "== 完成：$TAG  sha256=${SHA:0:12}  size=${SIZE}"
echo "   下载地址 https://github.com/${REPO}/releases/download/${TAG}/tslsentryd-arm64"
