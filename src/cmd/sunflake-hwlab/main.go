// Command sunflake-hwlab is the guarded hardware runner for the LUKS lab.
//
// It is the only component allowed to prepare or install to a spare disk.
// Kanban workers ask it for its fixed operations; they never get raw disk or
// reboot permissions, and a human records a one-time approval for anything
// destructive. See docs/hwlab-runbook.md.
//
//	sunflake-hwlab inventory     read-only: the disk mapping by serial
//	sunflake-hwlab status        read-only: the lock holder and recent runs
//	sunflake-hwlab run --dry-run the plan for one operation, changing nothing
//	sunflake-hwlab run --op OP   the operation, with the lock and the approval
package main

import (
	"os"

	"sunflake/installer/internal/hwlab"
)

func main() {
	os.Exit(hwlab.Main(os.Args[1:], os.Stdout, os.Stderr, hwlab.DefaultPaths()))
}
