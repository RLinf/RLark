// Package grpc adapts the Runtime Provider contract to the execution gRPC
// protocol.
//
// The client implements the internal runtime.Provider interface over gRPC; the
// server exposes a local Provider through the generated SDK. Protocol
// definitions live under proto/execution with generated Go bindings under
// sdks/execution-go/gen; regenerate them with "make proto-execution" using the
// pinned toolchain.
//
// Protocol major version 2 carries Runtime units, process declarations, and the
// binding revision, and advertises inventory, projection, legacy recovery,
// adoption, and reconcile-profile capabilities. The Coordinator enforces those
// advertisements during assembly admission. Protobuf messages are a wire
// encoding, not internal domain models: there is no generic extension list,
// Runtime-native escape hatch, or post-compile patch stage.
//
// Execution faults keep their typed codes across the wire. Convert maps stable
// fault codes such as InvalidArgument, NotFound, Conflict, PermissionDenied, and
// Unavailable to gRPC status codes and restores the execution fault category on
// the client side, so callers can keep using errors.Is and errors.As. The
// optional interceptors in execution/transport/grpc provide the same mapping for
// additional execution services.
//
// Request correlation and distributed tracing are not part of the protocol.
// Request IDs are only meaningful together with an end-to-end tracing
// implementation, which does not exist yet.
//
// Default Task controller configuration does not select remote Provider
// implementations; this transport is exercised by in-memory gRPC round-trip
// tests.
package grpc
