#!/usr/bin/env bash
# deploy.sh — Deploy Maia on a fresh machine.
#
# Usage:
#   ./scripts/deploy.sh              # Setup + run locally
#   ./scripts/deploy.sh --docker     # Setup + run via Docker
#   ./scripts/deploy.sh --check      # Verify prerequisites only
#
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$PROJECT_DIR"

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

info()  { echo -e "${BLUE}[INFO]${NC} $*"; }
ok()    { echo -e "${GREEN}[OK]${NC} $*"; }
warn()  { echo -e "${YELLOW}[WARN]${NC} $*"; }
fail()  { echo -e "${RED}[FAIL]${NC} $*"; exit 1; }

MODE="local"
CHECK_ONLY=false
for arg in "$@"; do
  case "$arg" in
    --docker) MODE="docker" ;;
    --check)  CHECK_ONLY=true ;;
    --help|-h)
      echo "Usage: $0 [--docker|--check|--help]"
      exit 0 ;;
  esac
done

# ── Prerequisites ─────────────────────────────────────────────────────────
info "Checking prerequisites..."

if [ "$MODE" = "docker" ]; then
  command -v docker &>/dev/null || fail "docker not found"
  ok "docker found"
else
  command -v go &>/dev/null || fail "go not found"
  GO_VERSION=$(go version | grep -oP 'go\K[0-9]+\.[0-9]+' | head -1)
  ok "Go $GO_VERSION"
fi

[ "$CHECK_ONLY" = true ] && { ok "All prerequisites met."; exit 0; }

# ── Config ────────────────────────────────────────────────────────────────
info "Setting up configuration..."

[ -f config.yaml ] || { cp config.example.yaml config.yaml; warn "Created config.yaml — edit with your LLM settings"; }
[ -f extensions_config.json ] || { cp extensions_config.example.json extensions_config.json; ok "Created extensions_config.json"; }
[ -f .env ] || { cp .env.example .env; warn "Created .env — set ANTHROPIC_AUTH_TOKEN"; }

[ -z "${ANTHROPIC_AUTH_TOKEN:-}" ] && warn "ANTHROPIC_AUTH_TOKEN not set — LLM calls may fail"

# ── Run ───────────────────────────────────────────────────────────────────
if [ "$MODE" = "docker" ]; then
  info "Building Docker image..."
  docker build -t maia:latest .
  docker stop maia 2>/dev/null || true
  info "Starting Maia on port 8002..."
  docker run --rm -d --name maia \
    -p 8002:8002 \
    -v "$(pwd)/config.yaml:/etc/maia/config.yaml:ro" \
    -v "$(pwd)/extensions_config.json:/etc/maia/extensions_config.json:ro" \
    -v maia-data:/app/.maia \
    --add-host=host.docker.internal:host-gateway \
    maia:latest
  ok "Running on http://localhost:8002"
else
  info "Building Maia binary..."
  CGO_ENABLED=1 go build -o maia ./cmd/maia/
  ok "Binary built: $(ls -lh maia | awk '{print $5}')"
  echo ""
  echo "  Maia Gateway:  http://localhost:8002"
  echo "  Press Ctrl+C to stop"
  echo ""
  exec ./maia --config config.yaml
fi
