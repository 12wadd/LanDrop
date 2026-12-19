package main

import (
	"fmt"
	"net/http"
	"time"

	"landrop/core"
)

func main() {
	app := core.New(core.Options{Port: 18888, Token: "headless"})
	ln, port, err := app.Listen()
	if err != nil {
		panic(err)
	}
	go http.Serve(ln, app.Handler())
	go func() {
		for {
			time.Sleep(3 * time.Second)
			app.SetPairIP(core.LocalIPv4())
		}
	}()
	fmt.Println("listen", port)
	select {}
}
