package main

import (
	_ "time/tzdata"

	salarysystem "haaziri/salary_system"
	"haaziri/salary_system/backend-go/app"
)

func main() {
	app.Run(salarysystem.EmbeddedFS)
}
