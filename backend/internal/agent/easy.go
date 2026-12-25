package agent

import (
	"runtime"
	"runtime/debug"
)

const (
	easyCores  = 2
	easyMemory = 160 << 20
)

// GoEasy keeps the agent, and the programs it starts, behind what the server
// is for: no more than two cores at a time, memory given back sooner, the last
// in line for the processor and the first to go when memory runs out.
func GoEasy() {
	runtime.GOMAXPROCS(min(easyCores, runtime.GOMAXPROCS(0)))
	debug.SetMemoryLimit(easyMemory)
	standBack()
}
