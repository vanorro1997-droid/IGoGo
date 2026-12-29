// Package db embeds the original schema for installations without Docker.
package db

import _ "embed"

//go:embed schema.sql
var Schema string
