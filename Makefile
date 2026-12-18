.PHONY: build build-cli build-server build-examples clean test demo help

help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Available targets:'
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-20s %s\n", $$1, $$2}'

build: build-cli build-server build-examples ## Build all components

build-cli: ## Build the gococo CLI (with -toolexec proxy)
	@echo "Building gococo CLI..."
	@go build -o gococo ./cmd/gococo

build-server: ## Build the central server
	@echo "Building central server..."
	@go build -o gococo-server cmd/gococo-server/main.go

build-examples: ## Build example services with coverage enabled
	@echo "Building example service 1 with coverage..."
	@cd examples/service1 && go build -cover -o service1
	@echo "Building example service 2 with coverage..."
	@cd examples/service2 && go build -cover -o service2

clean: ## Clean build artifacts
	@echo "Cleaning build artifacts..."
	@rm -f gococo-server
	@rm -f examples/service1/service1
	@rm -f examples/service2/service2
	@rm -f coverage.txt coverage.html
	@echo "Clean complete"

test: ## Run tests
	@echo "Running tests..."
	@go test -v ./...

fmt: ## Format code
	@echo "Formatting code..."
	@go fmt ./...

vet: ## Run go vet
	@echo "Running go vet..."
	@go vet ./...

lint: fmt vet ## Run linters

demo: build ## Run the demo script
	@echo "Starting demo..."
	@bash examples/run_demo.sh

install: ## Install the gococo-server binary
	@echo "Installing gococo-server..."
	@go install ./cmd/gococo-server

# Quick start commands
start-server: build-server ## Start the central server
	@echo "Starting central server on :8080..."
	@./gococo-server -addr :8080

start-service1: build-examples ## Start example service 1
	@echo "Starting service 1 on :8081 (coverage on :6060)..."
	@./examples/service1/service1

start-service2: build-examples ## Start example service 2
	@echo "Starting service 2 on :8082 (coverage on :6061)..."
	@./examples/service2/service2
