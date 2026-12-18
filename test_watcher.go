//go:build gococo_custom_runtime

package main

import (
	"fmt"
	"os"
	"runtime/coverage"
	"time"
)

// Simple test program to verify the coverage watcher API

func testFunc1() {
	fmt.Println("Executing testFunc1")
}

func testFunc2() {
	fmt.Println("Executing testFunc2")
}

func testFunc3() {
	fmt.Println("Executing testFunc3")
}

func main() {
	fmt.Println("Testing coverage change watcher")
	fmt.Println("================================")

	// Create a file to receive coverage changes
	f, err := os.Create("/tmp/coverage_changes.txt")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create file: %v\n", err)
		return
	}
	defer f.Close()

	// Set the change writer
	fmt.Println("Setting up coverage change watcher...")
	if err := coverage.SetChangeWriter(f); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to set change writer: %v\n", err)
		return
	}

	// Set a faster interval for testing (50ms)
	coverage.SetWatchInterval(50 * time.Millisecond)
	fmt.Printf("Watch interval: %v\n\n", coverage.GetWatchInterval())

	// Execute functions one by one with delays
	fmt.Println("Step 1: Calling testFunc1...")
	testFunc1()
	time.Sleep(200 * time.Millisecond) // Wait for watcher to detect change

	fmt.Println("\nStep 2: Calling testFunc2...")
	testFunc2()
	time.Sleep(200 * time.Millisecond)

	fmt.Println("\nStep 3: Calling testFunc3...")
	testFunc3()
	time.Sleep(200 * time.Millisecond)

	fmt.Println("\n================================")
	fmt.Println("Test complete. Check /tmp/coverage_changes.txt for coverage data")

	// Disable watcher
	coverage.SetChangeWriter(nil)
}
