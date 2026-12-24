//go:build !darwin && !linux

package node

// kernelBootID is unknown here: the hello leaves bootId out, and the router takes the newest process.
func kernelBootID() string { return "" }
