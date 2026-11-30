#!/usr/bin/env bash
# transformer-service compose e2e：管理面全链路 + 真实 PG store 测试。
# 用法：MST_ADMIN_KEY=e2e-key docker compose up -d --build 后执行本脚本。
set -eu
BASE=${BASE:-http://127.0.0.1:12348}
KEY=${MST_ADMIN_KEY:-e2e-key}
H="X-Admin-Key: $KEY"
fail() { echo "E2E FAIL: $*" >&2; exit 1; }
mkdir -p .e2e-tmp

echo "== healthz (no auth)"
curl -fsS "$BASE/healthz" | grep -q '"ok"' || fail healthz

echo "== auth matrix"
code=$(curl -s -o /dev/null -w '%{http_code}' "$BASE/admin/protocols"); [ "$code" = 401 ] || fail "no-key want 401 got $code"
code=$(curl -s -o /dev/null -w '%{http_code}' -H "X-Admin-Key: wrong" "$BASE/admin/protocols"); [ "$code" = 401 ] || fail "wrong-key want 401 got $code"

echo "== protocols: gemini outbound-only"
curl -fsS -H "$H" "$BASE/admin/protocols" > .e2e-tmp/e2e-protocols.json
python -c "
import json
d = json.load(open('.e2e-tmp/e2e-protocols.json', encoding='utf-8'))
by = {p['name']: p for p in d['protocols']}
g = by['gemini']
assert g['outbound'] and not g['inbound'], g
for n in ('anthropic', 'chat_completions', 'responses'):
    assert by[n]['inbound'] and by[n]['outbound'], n
print('protocols ok')
" || fail protocols

echo "== dryrun happy path (anthropic -> chat, with upstream sample)"
cat > .e2e-tmp/e2e-dryrun.json <<'EOF'
{
  "inbound": "anthropic",
  "outbound": "chat_completions",
  "native_model": "gpt-e2e",
  "body": {"model":"claude-e2e","max_tokens":64,"system":[{"type":"text","text":"s","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]},
  "upstream_body": {"id":"chatcmpl-e2e","object":"chat.completion","model":"gpt-e2e","choices":[{"index":0,"message":{"role":"assistant","content":"hello e2e"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}
}
EOF
curl -fsS -H "$H" -H 'Content-Type: application/json' --data-binary @.e2e-tmp/e2e-dryrun.json "$BASE/admin/dryrun" > .e2e-tmp/e2e-dryrun-out.json
python -c "
import json
d = json.load(open('.e2e-tmp/e2e-dryrun-out.json', encoding='utf-8'))
assert d['aggregate']['content'][0]['text'] == 'hello e2e', d.get('aggregate')
assert d['events'], 'events empty'
assert d['diagnostics'], 'diagnostics empty'
assert 'gpt-e2e' in json.dumps(d['wire']), 'wire model'
print('dryrun ok')
" || fail dryrun

echo "== dryrun strict rejected"
python -c "
import json
d = json.load(open('.e2e-tmp/e2e-dryrun.json', encoding='utf-8'))
d['strict'] = True
json.dump(d, open('.e2e-tmp/e2e-dryrun-strict.json', 'w', encoding='utf-8'))
"
code=$(curl -s -o .e2e-tmp/e2e-strict-out.json -w '%{http_code}' -H "$H" -H 'Content-Type: application/json' --data-binary @.e2e-tmp/e2e-dryrun-strict.json "$BASE/admin/dryrun")
[ "$code" = 400 ] || fail "strict want 400 got $code"
grep -q strict_rejected .e2e-tmp/e2e-strict-out.json || fail strict_rejected

echo "== diagnostics aggregate contains cache_control loss"
curl -fsS -H "$H" "$BASE/admin/diagnostics?code=dropped:cache_control" | grep -q 'dropped:cache_control' || fail diagnostics

echo "== matrix run request + history"
curl -fsS -H "$H" -H 'Content-Type: application/json' -d '{"kind":"request"}' "$BASE/admin/matrix/run" > .e2e-tmp/e2e-matrix.json
python -c "
import json
d = json.load(open('.e2e-tmp/e2e-matrix.json', encoding='utf-8'))
assert d['passed'] > 0 and d['failed'] == 0, d
print('matrix ok', d['passed'], 'passed')
" || fail matrix
curl -fsS -H "$H" "$BASE/admin/matrix/runs" | grep -q '"kind":"request"' || fail matrix-runs


echo "== dryrun oversize 413"
python -c "
import json
d = json.load(open('.e2e-tmp/e2e-dryrun.json', encoding='utf-8'))
d['body']['messages'][0]['content'] = 'x' * 5000000
json.dump(d, open('.e2e-tmp/e2e-dryrun-big.json', 'w', encoding='utf-8'))
"
code=$(curl -s -o /dev/null -w '%{http_code}' -H "$H" -H 'Content-Type: application/json' --data-binary @.e2e-tmp/e2e-dryrun-big.json "$BASE/admin/dryrun")
[ "$code" = 413 ] || fail "oversize want 413 got $code"

echo "== diagnostics events detail"
curl -fsS -H "$H" "$BASE/admin/diagnostics/events?code=dropped:cache_control&limit=5" | grep -q '"source":"dryrun"' || fail events

echo "== matrix remaining kinds"
for k in shape stream clone; do
  curl -fsS -H "$H" -H 'Content-Type: application/json' -d "{\"kind\":\"$k\"}" "$BASE/admin/matrix/run" > .e2e-tmp/e2e-matrix-$k.json
  python -c "
import json, sys
d = json.load(open('.e2e-tmp/e2e-matrix-$k.json', encoding='utf-8'))
assert d['failed'] == 0, (d['kind'], d['failed'])
print('matrix', d['kind'], 'ok', d['passed'], 'passed', d['skipped'], 'skipped')
" || fail "matrix $k"
done

echo "== runtime"
curl -fsS -H "$H" "$BASE/admin/runtime" | grep -q '"version"' || fail runtime

echo "== real PG store tests"
cd "$(dirname "$0")/../backend"
TEST_PG_DSN=${TEST_PG_DSN:-postgres://mst:mst@127.0.0.1:5434/mst?sslmode=disable} \
  GOTOOLCHAIN=go1.25.5 GOPROXY=https://goproxy.cn,direct \
  go test ./store -count=1 -v > ../.e2e-tmp/e2e-store.log 2>&1
store_exit=$?
tail -12 ../.e2e-tmp/e2e-store.log
[ "$store_exit" = 0 ] || fail "store tests exit $store_exit"
echo "E2E ALL OK"