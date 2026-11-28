// Command fakeaquarea runs the fake ESP for local development and demos.
package main

import (
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"aquarea-control/internal/fake"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	tank, err := strconv.ParseFloat(env("FAKE_TANK", "45"), 64)
	if err != nil {
		log.Fatalf("FAKE_TANK: %v", err)
	}
	tick, err := time.ParseDuration(env("FAKE_TICK", "10s"))
	if err != nil {
		log.Fatalf("FAKE_TICK: %v", err)
	}
	sim := fake.New(fake.Config{Tank: tank, Power: true, Mode: "heat", TankSet: 50, Tick: tick})
	defer sim.Close()
	addr := env("LISTEN_ADDR", ":8080")
	log.Printf("fake aquarea on %s (tank %.1f, tick %s)", addr, tank, tick)
	log.Fatal(http.ListenAndServe(addr, sim.HandlerWithPassword(env("FAKE_PASSWORD", "x"))))
}
