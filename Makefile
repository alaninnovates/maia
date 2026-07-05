# ── Build ─────────────────────────────────────────────────────────────────
build:         ## Build the Maia binary
	go build -o maia ./cmd/maia/

# ── Run ───────────────────────────────────────────────────────────────────
run: build     ## Run Maia gateway only (port 8002)
	./maia --config config.yaml

dev:           ## Run gateway with auto-reload (requires air)
	air -c .air.toml

frontend-install: ## Install frontend dependencies if needed
	@if [ ! -d "frontend/node_modules" ]; then \
		echo "node_modules not found in frontend, running npm install..."; \
		(cd frontend && npx npm install); \
	fi

dev-full: frontend-install ## Run gateway + frontend (gateway :8002, frontend :3000)
	@$(MAKE) build
	@echo "Starting gateway on :8002..."
	@./maia --config config.yaml &>/tmp/maia.log & MAIA_PID=$$!; \
		echo "Gateway PID: $$MAIA_PID"; \
		until curl -s http://localhost:8002/api/models >/dev/null 2>&1; do sleep 1; done; \
		echo "Gateway ready."; \
		echo "Starting frontend on :3000..."; \
		cd frontend && MAIA_INTERNAL_GATEWAY_BASE_URL=http://localhost:8002 npx pnpm dev; \
		kill $$MAIA_PID 2>/dev/null

dev-stop:      ## Stop locally-running gateway and frontend
	@pkill -f "./maia" 2>/dev/null || true
	@pkill -f "next dev" 2>/dev/null || true
	@echo "Stopped."

# ── Test ──────────────────────────────────────────────────────────────────
test:          ## Run all tests
	go test ./...

test-race:     ## Run tests with race detector
	go test -race ./...

# ── Lint ──────────────────────────────────────────────────────────────────
lint:          ## Run go vet
	go vet ./...

# ── Setup ─────────────────────────────────────────────────────────────────
config:        ## Create config files from templates (first-time)
	@test -f config.yaml || cp config.example.yaml config.yaml
	@test -f extensions_config.json || cp extensions_config.example.json extensions_config.json
	@test -f .env || cp .env.example .env
	@echo "Config files created — edit config.yaml and .env with your settings."

setup: config  ## First-time setup
	@echo ""
	@echo "Setup complete. Next steps:"
	@echo "  1. Edit config.yaml — set your LLM provider and api_key"
	@echo "  2. Edit .env — set LLM_AUTH_TOKEN"
	@echo "  3. Run: make dev-full"
	@echo ""

# ── Clean ─────────────────────────────────────────────────────────────────
clean:         ## Remove binary and runtime data
	rm -f maia maia.exe
	rm -rf .maia/

# ── Help ──────────────────────────────────────────────────────────────────
help:          ## Show this help
	@grep -E '^[a-zA-Z-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2}'

.PHONY: build run dev dev-full dev-stop test test-race lint config setup clean help
