package main

import (
	"fmt"
	"net/http"

	_ "github.com/gococo/gococo"
)

// Demo service that demonstrates real-time coverage push

func handler1(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "Hello from handler1!\n")
}

func handler2(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "Hello from handler2!\n")
}

func handler3(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "Hello from handler3!\n")
}

func main() {
	http.HandleFunc("/api/test1", handler1)
	http.HandleFunc("/api/test2", handler2)
	http.HandleFunc("/api/test3", handler3)

	fmt.Println("Service starting on :8081")
	fmt.Println("Try calling:")
	fmt.Println("  curl http://localhost:8081/api/test1")
	fmt.Println("  curl http://localhost:8081/api/test2")
	fmt.Println("  curl http://localhost:8081/api/test3")
	fmt.Println()
	fmt.Println("Coverage changes will be pushed to the central server automatically")

	if err := http.ListenAndServe(":8081", nil); err != nil {
		panic(err)
	}
}
