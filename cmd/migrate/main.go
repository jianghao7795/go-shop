package main

import (
	"fmt"
	"os"
	"shop/internal/api"
	"shop/internal/config"
	"shop/internal/database"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Database migration complete.")
}

func run() error {
	if _, err := config.Load(); err != nil {
		return err
	}
	db, err := database.Open()
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	return api.MigrateDatabase(db)
}
