#!/bin/bash

# Demo script for gococo
# This script demonstrates the full workflow of the gococo system

set -e

echo "=== gococo Demo Script ==="
echo ""

# Clean up any previous builds
echo "Cleaning up previous builds..."
rm -f examples/service1/service1
rm -f examples/service2/service2
rm -f coverage.txt coverage.html

# Build the central server
echo "Building central server..."
go build -o gococo-server cmd/gococo-server/main.go

# Build service 1 with coverage
echo "Building service 1 with coverage..."
cd examples/service1
go build -cover -o service1
cd ../..

# Build service 2 with coverage
echo "Building service 2 with coverage..."
cd examples/service2
go build -cover -o service2
cd ../..

echo ""
echo "=== Starting Services ==="
echo ""

# Start central server in background
echo "Starting central server on :8080..."
./gococo-server -addr :8080 &
SERVER_PID=$!
sleep 2

# Start service 1 in background
echo "Starting service 1 on :8081 (coverage on :6060)..."
./examples/service1/service1 &
SERVICE1_PID=$!
sleep 2

# Start service 2 in background
echo "Starting service 2 on :8082 (coverage on :6061)..."
./examples/service2/service2 &
SERVICE2_PID=$!
sleep 2

# Cleanup function
cleanup() {
    echo ""
    echo "=== Cleaning up ==="
    kill $SERVER_PID $SERVICE1_PID $SERVICE2_PID 2>/dev/null || true
    wait 2>/dev/null || true
    echo "All services stopped"
}

trap cleanup EXIT

echo ""
echo "=== Registering Services with Central Server ==="
echo ""

# Register service 1
echo "Registering service 1..."
curl -s -X POST http://localhost:8080/api/services/register \
  -H "Content-Type: application/json" \
  -d '{"name":"service1","url":"http://localhost:6060/gococo"}' | jq .

# Register service 2
echo "Registering service 2..."
curl -s -X POST http://localhost:8080/api/services/register \
  -H "Content-Type: application/json" \
  -d '{"name":"service2","url":"http://localhost:6061/gococo"}' | jq .

echo ""
echo "=== Testing Services (Generating Coverage) ==="
echo ""

# Test service 1 endpoints
echo "Testing service 1..."
curl -s http://localhost:8081/
curl -s http://localhost:8081/hello?name=Alice
curl -s http://localhost:8081/add?a=5\&b=3
curl -s http://localhost:8081/multiply?a=4\&b=7

# Test service 2 endpoints
echo ""
echo "Testing service 2..."
curl -s http://localhost:8082/
curl -s http://localhost:8082/divide?a=10\&b=2
curl -s http://localhost:8082/subtract?a=15\&b=5

echo ""
echo ""
echo "=== Checking Service Health ==="
echo ""

echo "Service 1 health:"
curl -s http://localhost:6060/gococo/health | jq .

echo "Service 2 health:"
curl -s http://localhost:6061/gococo/health | jq .

echo ""
echo "=== Listing Registered Services ==="
echo ""

curl -s http://localhost:8080/api/services | jq .

echo ""
echo "=== Collecting Coverage from All Services ==="
echo ""

curl -s http://localhost:8080/api/coverage/collect | jq .

echo ""
echo "=== Generating Merged Coverage Report ==="
echo ""

# Get merged coverage profile
curl -s http://localhost:8080/api/coverage/merge > coverage.txt

echo "Coverage profile saved to coverage.txt"
echo ""

# Show coverage summary
echo "Coverage summary:"
go tool cover -func=coverage.txt 2>/dev/null || echo "Note: Coverage data may be empty if runtime/coverage is not fully supported"

echo ""
echo "=== Generating HTML Report ==="
echo ""

go tool cover -html=coverage.txt -o coverage.html 2>/dev/null && \
  echo "HTML report generated: coverage.html" || \
  echo "Note: Could not generate HTML report"

echo ""
echo "=== Testing Clear Coverage ==="
echo ""

curl -s -X POST http://localhost:8080/api/coverage/clear | jq .

echo ""
echo "=== Demo Complete ==="
echo ""
echo "Services are still running. Press Ctrl+C to stop all services."
echo ""

# Wait for user to press Ctrl+C
wait
