// Package grpc adapts the Workload Adapter contract to the execution gRPC
// protocol.
//
// The client implements the internal workload Adapter interface over gRPC; the
// server exposes a local Adapter through the generated SDK. Protocol definitions
// live under proto/execution with generated Go bindings under
// sdks/execution-go/gen; regenerate them with "make proto-execution" using the
// pinned toolchain.
//
// # Workload configuration envelope
//
// A remote Adapter receives a canonical WorkloadConfiguration: the common Pod
// template, opaque workload parameters, and a versioned carrier envelope. The
// WorkloadSelector and the frozen CarrierSelector must agree with that envelope.
// The Adapter strictly validates its own parameters and emits exactly one
// complete Plan. TaskSnapshot.configuration stays a JSON TypedValue, and
// Environment envelopes are resolved separately.
//
// # Unit and process wire representation
//
// Protocol major version 2 carries Environment requirements, Pod-template
// mutation targets, Workload and Runtime units, process declarations, and the
// binding revision. A Plan round trip preserves execution declarations,
// Runtime-assembled units, and the binding revision, so a remote Adapter sees
// the same declarative contract as a local one. Units are opaque JSON on the
// wire: the transport does not interpret Runtime, workload, or unit semantics.
//
// The protocol also advertises inventory, projection, legacy recovery,
// adoption, and reconcile-profile capabilities, which the Coordinator enforces
// during assembly admission. Legacy recovery and transport checks keep their
// existing contract; no uniform version-negotiation platform is implied.
//
// # Fault mapping
//
// Convert maps stable execution fault codes such as InvalidArgument, NotFound,
// Conflict, PermissionDenied, and Unavailable to gRPC status codes and restores
// the execution fault category on the client side, so callers can keep using
// errors.Is and errors.As. The optional interceptors in
// execution/transport/grpc provide the same mapping for additional execution
// services.
//
// Default Task controller configuration does not select remote Adapter
// implementations; this transport is exercised by in-memory gRPC round-trip
// tests.
package grpc
