package main

import (
	"os"

	"github.com/CodingNinja/swairm/internal/app"
)

func main() { os.Exit(app.Main(os.Args[1:])) }
