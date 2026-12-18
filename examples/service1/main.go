package main

import (
	"fmt"
	"log"
	"net/http"
	"time"

	_ "github.com/gococo/gococo"
)

func main() {
	// Example service with some functions to test coverage
	http.HandleFunc("/", handleRoot)
	http.HandleFunc("/hello", handleHello)
	http.HandleFunc("/add", handleAdd)
	http.HandleFunc("/multiply", handleMultiply)

	log.Println("Service 1 starting on :8081")
	log.Println("Coverage endpoint available at http://localhost:6060/gococo")
	if err := http.ListenAndServe(":8081", nil); err != nil {
		log.Fatal(err)
	}
}

func handleRoot(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "Service 1 - Root endpoint\n")
}

func handleHello(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		name = "World"
	}
	fmt.Fprintf(w, "Hello, %s! Time: %s\n", name, time.Now().Format(time.RFC3339))
}

func handleAdd(w http.ResponseWriter, r *http.Request) {
	a := r.URL.Query().Get("a")
	b := r.URL.Query().Get("b")

	if a == "" || b == "" {
		http.Error(w, "Parameters a and b are required", http.StatusBadRequest)
		return
	}

	var aNum, bNum int
	if _, err := fmt.Sscanf(a, "%d", &aNum); err != nil {
		http.Error(w, "Invalid parameter a", http.StatusBadRequest)
		return
	}
	if _, err := fmt.Sscanf(b, "%d", &bNum); err != nil {
		http.Error(w, "Invalid parameter b", http.StatusBadRequest)
		return
	}

	result := add(aNum, bNum)
	fmt.Fprintf(w, "Result: %d + %d = %d\n", aNum, bNum, result)
}

func handleMultiply(w http.ResponseWriter, r *http.Request) {
	a := r.URL.Query().Get("a")
	b := r.URL.Query().Get("b")

	if a == "" || b == "" {
		http.Error(w, "Parameters a and b are required", http.StatusBadRequest)
		return
	}

	var aNum, bNum int
	if _, err := fmt.Sscanf(a, "%d", &aNum); err != nil {
		http.Error(w, "Invalid parameter a", http.StatusBadRequest)
		return
	}
	if _, err := fmt.Sscanf(b, "%d", &bNum); err != nil {
		http.Error(w, "Invalid parameter b", http.StatusBadRequest)
		return
	}

	result := multiply(aNum, bNum)
	fmt.Fprintf(w, "Result: %d * %d = %d\n", aNum, bNum, result)
}

func add(a, b int) int {
	return a + b
}

func multiply(a, b int) int {
	return a * b
}
