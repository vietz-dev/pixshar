package main

import (
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"log"
	"os"
	"pixshar-go/bootstrap"
	"pixshar-go/pixshar"
)

func main() {
	env := config.ReadEnv(".")
	app := pixshar.New(env)
	if len(os.Args) == 1 || os.Args[1] == "serve" {
		if err := app.Check(); err != nil {
			log.Fatal(err)
		}
		metrics, err := app.OpenMetrics()
		if err != nil {
			log.Fatal(err)
		}
		if metrics != nil {
			defer metrics.Close()
		}
	}
	laravel.Run(bootstrap.Options(env, app))
}
