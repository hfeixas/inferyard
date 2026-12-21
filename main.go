package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"switchyard/internal/detect"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "scan" {
		found, err := detect.Find(context.Background(), detect.Options{})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for i := range found {
			if len(found[i].Models) > 3 {
				found[i].Models = found[i].Models[:3]
			}
			line, _ := json.Marshal(found[i])
			fmt.Println(string(line))
		}
		return
	}
	fmt.Println("usage: switchyard scan")
}
