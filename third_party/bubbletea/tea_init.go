package tea

// Supertree defers v1's terminal colour probe to internal/tui.Run, before the
// legacy program acquires input. Merely linking the native CLI must do no I/O.
