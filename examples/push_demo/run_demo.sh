#!/bin/bash

# Real-Time Coverage Push Demo Script

set -e

echo "========================================="
echo "gococo Real-Time Coverage Push Demo"
echo "========================================="
echo ""

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# Check if custom Go is in PATH
if ! command -v go &> /dev/null || ! go version | grep -q "1.25"; then
    echo -e "${YELLOW}Warning: Custom Go toolchain not detected${NC}"
    echo "Please run: export PATH=<custom-go-dir>/bin:\$PATH"
    echo ""
    read -p "Continue anyway? (y/n) " -n 1 -r
    echo
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
        exit 1
    fi
fi

# Build components
echo -e "${GREEN}[1/5] Building gococo server...${NC}"
cd ../../..
go build -o gococo-server cmd/gococo-server/main.go

echo -e "${GREEN}[2/5] Building demo service with coverage...${NC}"
cd examples/push_demo/service
go build -cover -covermode=atomic -o demo-service main.go

echo -e "${GREEN}[3/5] Starting central server...${NC}"
cd ../../..
./gococo-server &
SERVER_PID=$!
echo "Server PID: $SERVER_PID"
sleep 2

echo -e "${GREEN}[4/5] Starting demo service with push mode...${NC}"
cd examples/push_demo/service

export GOCOCO_PUSH_ENABLED=true
export GOCOCO_PUSH_SERVER=http://localhost:8080
export GOCOCO_SERVICE_NAME=demo-service
export GOCOCO_PUSH_INTERVAL=100ms

./demo-service &
SERVICE_PID=$!
echo "Service PID: $SERVICE_PID"
sleep 2

echo -e "${GREEN}[5/5] Triggering coverage changes...${NC}"
echo ""
echo "Calling endpoints to generate coverage data:"
echo ""

for i in 1 2 3; do
    echo -e "${YELLOW}→ Calling /api/test${i}${NC}"
    curl -s http://localhost:8081/api/test${i}
    echo ""
    sleep 1
done

echo ""
echo -e "${GREEN}✓ Demo complete!${NC}"
echo ""
echo "Check the server logs above for coverage push notifications like:"
echo "  [gococo-server] received coverage push from demo-service at ..."
echo ""
echo -e "${YELLOW}Press Enter to stop services and clean up...${NC}"
read

# Cleanup
echo ""
echo "Cleaning up..."
kill $SERVICE_PID 2>/dev/null || true
kill $SERVER_PID 2>/dev/null || true
cd ../../..
rm -f gococo-server
rm -f examples/push_demo/service/demo-service

echo -e "${GREEN}✓ Cleanup complete${NC}"
