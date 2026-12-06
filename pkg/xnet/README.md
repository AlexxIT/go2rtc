# Extended networking

The `xnet` package extends Go's standard networking packages with shared functionality for media streaming and IP camera communication.

The package is named `xnet` to avoid naming conflicts with the standard `net` package.

## Features

- TCP and TLS dialing with protocol-specific default ports.
- Compatibility with legacy devices and self-signed certificates.
- HTTP/1.1 client designed for long-lived media streams and protocol upgrades.
- Direct access to the underlying connection with preserved buffered data.
- Basic and Digest HTTP authentication.
- Network, HTTP header and TLS utilities.

## HTTP client

Unlike the standard `net/http` client, the xnet client:

- Uses dedicated connections without a connection pool.
- Reuses connections during authentication and redirects when possible.
- Requires no dedicated background goroutines for active connections.
- Provides direct control over connection deadlines.
- Closes the connection when the response body is closed.

The implementation relies on Go's standard HTTP request serialization and response parsing.

It is not intended to replace `net/http` for general-purpose HTTP requests.
