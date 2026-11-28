//go:build !unix && !windows

package fibbench

import "time"

// cpuTime is not measured on this platform; cpu-ns/task reports zero.
func cpuTime() time.Duration { return 0 }
