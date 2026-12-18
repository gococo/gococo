package main

import (
	"fmt"
	"log"
	"net/http"
	"os"

	_ "github.com/gococo/gococo"
)

func main() {
	// Example service 2 with different coverage port
	os.Setenv("GOCOCO_PORT", "6061")

	http.HandleFunc("/", handleRoot)
	http.HandleFunc("/divide", handleDivide)
	http.HandleFunc("/subtract", handleSubtract)

	log.Println("Service 2 starting on :8082")
	log.Println("Coverage endpoint available at http://localhost:6061/gococo")
	if err := http.ListenAndServe(":8082", nil); err != nil {
		log.Fatal(err)
	}
}

func handleRoot(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "Service 2 - Root endpoint\n")
}

func handleDivide(w http.ResponseWriter, r *http.Request) {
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

	if bNum == 0 {
		http.Error(w, "Division by zero", http.StatusBadRequest)
		return
	}

	result := divide(aNum, bNum)
	fmt.Fprintf(w, "Result: %d / %d = %d\n", aNum, bNum, result)
}

func handleSubtract(w http.ResponseWriter, r *http.Request) {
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

	result := subtract(aNum, bNum)
	fmt.Fprintf(w, "Result: %d - %d = %d\n", aNum, bNum, result)
}

func divide(a, b int) int {
	return a / b
}

func subtract(a, b int) int {
	return a - b
}
