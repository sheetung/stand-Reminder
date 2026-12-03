//go:build !windows

package desktop

func Open() error { return nil }

func Close() error { return nil }

func AcquireSingleInstance() bool { return true }
