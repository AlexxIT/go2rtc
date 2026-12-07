# WebSocket

WebSocket client and server for HTTP/1.1 connections. The client uses `xnet` for HTTP authentication, redirects, TLS and connection timeouts. Text and binary messages, fragmentation, control frames and JSON helpers are supported. WebSocket extensions such as compression are not supported.

## Client

```go
ws, err := websocket.Dial(address)
```

Use a `Dialer` to supply additional headers or customize timeouts:

```go
dialer := websocket.Dialer{
    Header: http.Header{
        "Sec-WebSocket-Protocol": {"binary"},
    },
    Timeout: 10 * time.Second,
}
ws, err := dialer.Dial(address)
```

The timeout applies separately to DNS/TCP/TLS and each HTTP exchange, as in `xnet.Client`. Zero uses the default (5 seconds); a negative value disables both limits. It does not limit the established WebSocket connection. Use `SetReadDeadline` and `SetWriteDeadline` for subsequent traffic.

## Binary stream

`ws.BinaryStream()` returns a `net.Conn` for tunneling byte-oriented protocols. Each non-empty write sends one binary message. Reads hide message and fragment boundaries and deliver bytes without waiting for a complete message. Call it once before reading; do not mix stream reads with message or JSON reads.

The application supplies any required WebSocket subprotocol via `Dialer.Header`. For example, RTSP over WebSocket on Axis cameras uses `binary`.
