// Package fakes holds simple in-memory fakes of the contract seams for tests: Clock, SecretStore,
// LeaseOracle, EventSink, Storage, Syncer, AgentStateSync, AgentAdapter, AgentProcess, Tokenizer,
// RouterClient, PortTunnel, PowerEvents, JobStore and CommandKeeper. They are deterministic, safe for
// concurrent use, and record what they were asked to do. Callbacks run synchronously on the goroutine
// that triggers them.
package fakes
