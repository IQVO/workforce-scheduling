// Package analytics embeds the golang-migrate SQL files of the ANALYTICAL database of this service (ADR 0021): the tables of
// the KPI projection, written only by the projector and read by the reports. It is a database of its own with a migration
// set of its own (the OLTP set is the parent package), so the binary carries its schema and the image needs no files on disk.
// Every table is a projection of the service's own events: disposable, and rebuilt by replaying the topic from the start.
package analytics

import "embed"

// FS holds the NNNN_name.up.sql and NNNN_name.down.sql files at its root.
//
//go:embed *.sql
var FS embed.FS
