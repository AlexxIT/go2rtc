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
- Accepting connections without giving up on errors, such as running out of file descriptors.

## HTTP client

Unlike the standard `net/http` client, the xnet client:

- Uses dedicated connections without a connection pool.
- Reuses connections during authentication and redirects when possible.
- Requires no dedicated background goroutines for active connections.
- Provides direct control over connection deadlines.
- Closes the connection when the response body is closed.

The implementation relies on Go's standard HTTP request serialization and response parsing.

It is not intended to replace `net/http` for general-purpose HTTP requests.

### Timeouts

The package-level `Do` and `Open` functions use `DefaultClient`. Use a separate `Client` to customize timeouts:

```go
client := xnet.Client{
    DialTimeout:      5 * time.Second,
    HandshakeTimeout: 15 * time.Second,
}
res, err := client.Do(req)
```

Both fields default to `core.ConnDialTimeout` (5 seconds) when zero. A negative value disables the corresponding timeout. `DialTimeout` covers DNS, TCP and TLS. `HandshakeTimeout` limits network I/O during each HTTP exchange, including intermediate response bodies, and is renewed for authentication retries and redirects. Neither timeout limits the final response body. The request context still controls the entire connection lifetime; use connection deadlines to limit subsequent reads and writes.
