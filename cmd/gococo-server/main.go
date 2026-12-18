package main

import (
	"flag"
	"log"

	"github.com/gococo/gococo/server"
)

func main() {
	addr := flag.String("addr", ":8080", "Address to listen on")
	flag.Parse()

	srv := server.NewHTTPServer()
	log.Printf("Starting gococo central server on %s\n", *addr)
	if err := srv.Start(*addr); err != nil {
		log.Fatalf("Server error: %v\n", err)
	}
}
