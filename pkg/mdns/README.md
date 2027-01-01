# mDNS / DNS-SD

A lightweight IPv4 Multicast DNS (mDNS) and DNS-Based Service Discovery (DNS-SD) implementation. It provides service discovery, direct queries to known devices, and local service publishing, including HomeKit (`_hap._tcp.local.`).

## Comparison with miekg/dns

The previous implementation used [miekg/dns](https://pkg.go.dev/github.com/miekg/dns@v1.1.73) for DNS message encoding and decoding. The comparison below therefore distinguishes wire-format capabilities from mDNS protocol behavior.

| Feature | miekg/dns v1.1.73 | go2rtc (`pkg/mdns`) |
| --- | --- | --- |
| DNS message encoding and decoding | General-purpose | Specialized for mDNS |
| Header, questions, answer, authority and additional sections | Supported | Supported |
| A, PTR, TXT and SRV records | Supported | Supported |
| AAAA, CNAME, NS, MX, SOA and other record types | Supported | Headers decoded; RDATA skipped; encoding unsupported |
| DNS name compression | Read and write | Read only |
| Compressed PTR and SRV targets | Supported | Supported on receive |
| DNS name escaping | General DNS presentation syntax, including decimal escapes | Literal dot and backslash escapes for DNS-SD |
| DNS message ID and flags | General DNS header | ID zero except in legacy unicast responses, which repeat the query ID; flags retained |
| SRV priority and weight | Read and write | Ignored on receive; zero on send |
| DNS over UDP and TCP | General client/server APIs | IPv4 UDP only, with custom multicast transport |
| DNS over TLS, EDNS(0), DNSSEC, TSIG, zone transfers, dynamic updates | Supported | Out of scope |
| Service discovery and publishing | Application-managed | Built-in, limited DNS-SD implementation |
| External DNS codec dependency | Required | None |

## Standards coverage

**Supported** means the listed feature is implemented within the package's scope. **Partial** means some behavior required by the standard is missing. These are implementation-level assessments, not formal conformance results.

| Standard | Scope | Coverage | Notes |
| --- | --- | --- | --- |
| [RFC 1035](https://www.rfc-editor.org/rfc/rfc1035.html) | DNS message format | Partial | Core message format, names and selected record types; no general DNS resolver or server |
| [RFC 2782](https://www.rfc-editor.org/rfc/rfc2782.html) | SRV records | Partial | Target and port; no priority/weight selection |
| [RFC 4343](https://www.rfc-editor.org/rfc/rfc4343.html) | DNS case insensitivity | Supported | ASCII-only case folding; original name bytes preserved by the decoder |
| [RFC 6762](https://www.rfc-editor.org/rfc/rfc6762.html) | Multicast DNS | Partial | Basic IPv4 browsing and responding, without the full mDNS state machine |
| [RFC 6763](https://www.rfc-editor.org/rfc/rfc6763.html) | DNS-Based Service Discovery | Partial | PTR enumeration, SRV/TXT lookup within a response and IPv4 address resolution |
| [RFC 9267](https://www.rfc-editor.org/rfc/rfc9267.html) | Defensive DNS record processing (informational) | Selected recommendations | Bounds checks, compression loop prevention and validation of record lengths and section counts |

### DNS wire format

| Feature | Reference | Coverage |
| --- | --- | --- |
| Length-prefixed labels and root terminator | RFC 1035 §3.1 | Supported |
| Maximum label length (63 bytes) and expanded name length (255 bytes) | RFC 1035 §2.3.4 | Supported |
| Message sections and record headers | RFC 1035 §4.1 | Supported |
| Compression pointers | RFC 1035 §4.1.4 | Decode only; backward, non-overlapping references |
| Exact RDATA bounds for PTR and SRV names | RFC 1035 §4.1.3–4.1.4 | Supported |
| ASCII case-insensitive DNS name matching | RFC 4343 §3 | Supported |
| Escaped dots and backslashes in instance names | RFC 6763 §4.3 | Supported |
| Empty TXT record encoding and 255-byte TXT string limit | RFC 6763 §6.1–6.2 | Supported on send; zero-length RDATA also accepted on receive |

### Multicast DNS

| Feature | RFC 6762 | Coverage | Notes |
| --- | --- | --- | --- |
| IPv4 multicast (`224.0.0.251:5353`) | §3, §5 | Supported | Multi-interface discovery and local responses |
| One-shot / direct queries | §5.1 | Partial | Direct queries use an ephemeral UDP port; receive legacy unicast responses without ID matching |
| Continuous queries and exponential backoff | §5.2 | Partial | Fixed-interval retries within a short discovery window; no continuous browsing |
| QU questions (unicast-response bit) | §5.4, §18.12 | Not supported | Responder accepts only plain IN-class PTR questions |
| Legacy unicast responses | §6.7 | Supported | Replies to the sender with the query ID, question, short TTLs and no cache-flush bit |
| Known-answer suppression | §7.1 | Not supported | No suppression of already-known records |
| Probing, announcements and conflict resolution | §8–9 | Not supported | Responds to queries; no name ownership negotiation |
| Goodbye records (TTL=0) | §10.1 | Partial | Ignored during discovery; no cache eviction or outgoing goodbye announcements |
| Cache-flush bit | §10.2, §18.13 | Partial | Set on outgoing TXT, SRV and A records; no receiving cache-flush processing |
| Packet size | §17 | Partial | 9000-byte receive buffer; no outbound MTU-aware splitting or size enforcement |
| Message ID and response flags | §18.1–18.4 | Partial | Zero multicast ID, QR filtering and authoritative replies; no full header validation |
| Compressed SRV targets | §18.14 | Supported on receive | Outgoing names are uncompressed |
| IPv6 multicast (`ff02::fb`) | §3 | Not supported | IPv4 only |

### DNS-Based Service Discovery

| Feature | RFC 6763 | Coverage | Notes |
| --- | --- | --- | --- |
| PTR service instance enumeration | §4 | Supported | Multiple instances in one response, including instances sharing an IP address |
| Instance names | §4.1–4.3 | Partial | Incoming names preserve UTF-8 bytes and literal dots/backslashes; published names sanitize non-alphanumeric bytes to hyphens |
| SRV endpoint resolution | §5 | Partial | Resolves target, port and A records from the same message; no separate follow-up queries |
| TXT metadata | §6 | Partial | Key/value map and empty TXT support; keys remain case-sensitive, exact duplicates use the last value, and bare keys are indistinguishable from empty values |
| Service type enumeration | §9 | Partial | Responder answers `_services._dns-sd._udp.local.` for its configured service; no dedicated full enumeration client |
| Additional record generation | §12.1 | Partial | Includes TXT, SRV and A with PTR responses; no AAAA or full type-specific responder |
| Service subtypes and domain enumeration | §7, §11 | Not supported | No dedicated subtype or browsing-domain support |

## Discovery behavior

- Processes every matching PTR in the answer section, rather than just the first.
- Deduplicates complete entries by the full, ASCII case-folded service instance name, not by IP address.
- Allows incomplete entries to be reported again when a later response contains the missing information.
- Searches answer, authority and additional sections for related records in the same message.
- Prefers an advertised IPv4 address matching the packet sender; otherwise uses the first matching A record.
- `Query` stops at the first complete entry, or returns the last incomplete entry if no complete response arrives.

There is no persistent record cache or merging of records across separate messages. This is a short-lived discovery API, not a continuously updated service registry.
