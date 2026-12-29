package migrations

import _ "embed"

//go:embed 001_initial.sql
var Initial string

//go:embed 002_commercial.sql
var Commercial string

//go:embed 003_inventory_batches.sql
var InventoryBatches string

//go:embed 004_instrumentation.sql
var Instrumentation string

//go:embed 005_dispensing_maintenance.sql
var DispensingMaintenance string
