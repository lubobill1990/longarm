// devserve runs the phone core on a computer (developing the app's UI):
//
//	go run ./internal/mobile/devserve -dir <a longarm config dir> [-phone "Mi 10S"]
//
// and prints the page's URL. -phone: as on an Android phone of that model
// (This phone, #/phone; its operations need the app's native side).
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"

	"longarm/internal/mobile"
)

func main() {
	dir := flag.String("dir", "", "longarm config dir (hub.toml, tls/)")
	phone := flag.String("phone", "", "as on an Android phone of this model (API 33)")
	flag.Parse()
	c, err := mobile.Start(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *phone != "" {
		c.SetPhone(mobile.PhoneEnv{LibDir: "/data/app/dev.longarm.app/lib/arm64", Package: "dev.longarm.app", Model: *phone, SDK: 33})
	}
	fmt.Println(c.URL())
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	<-ch
	c.Stop()
}
