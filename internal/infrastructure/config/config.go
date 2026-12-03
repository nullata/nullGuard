// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package config

import (
	"log"
	"os"
	"strconv"

	"github.com/joho/godotenv"
)

// LoadEnv loads environment variables from .env file
// Should be called once at application startup
func LoadEnv() {
	// get current working directory for debugging
	cwd, _ := os.Getwd()
	log.Printf("Looking for .env file in: %s", cwd)

	if err := godotenv.Load(); err != nil {
		log.Printf("Warning: could not load .env file: %v", err)
		log.Printf("Using system environment variables only")
	} else {
		log.Printf("Successfully loaded .env file")
	}
}

// GetEnv retrieves an environment variable with a default fallback
func GetEnv(envVar, defaultVal string) string {
	value := os.Getenv(envVar)
	if value == "" {
		return defaultVal
	}
	return value
}

// GetEnvInt retrieves an environment variable as an integer. An unset or
// non-numeric value logs a warning and returns fallback; it never exits, so
// a missing optional setting can't take the whole process down when a page
// reads it.
func GetEnvInt(envVar string, fallback int) int {
	value := os.Getenv(envVar)
	if value == "" {
		log.Printf("Warning: %s is not set, using default %d", envVar, fallback)
		return fallback
	}
	parseInt, err := strconv.Atoi(value)
	if err != nil {
		log.Printf("Warning: %s=%q is not a valid integer, using default %d", envVar, value, fallback)
		return fallback
	}
	return parseInt
}
