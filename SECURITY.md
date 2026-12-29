# Security Policy

## Reporting a Vulnerability

Please report security vulnerabilities privately using GitHub's [Report a vulnerability](https://github.com/AlexxIT/go2rtc/security/advisories/new) feature.

A report should include:

- Affected version.
- Steps to reproduce the vulnerability.
- A working proof of concept.
- A clear explanation of the real-world security impact.

## Security Model

The go2rtc API is intended for trusted users and applications.
Full API access may also provide access to the host system.
This is documented in the [Security](https://github.com/AlexxIT/go2rtc#security) section of the README.

Reports describing this documented behavior are considered duplicates.
However, bypasses of explicitly configured security restrictions are valid security concerns.

## Out of Scope

- Application crashes (panics) caused by malformed input, without a demonstrated security impact. 
  Please report these as regular issues.
- Documented functionality and known security limitations.
- Issues resulting from insecure deployment or configuration.
- Theoretical vulnerabilities without a reproducible proof of concept.

## AI-Generated Reports

AI tools can be useful for security research, but their output should not be taken at face value.

Please verify your findings before submitting a report.
Unverified AI-generated reports waste maintainers' time and may be closed without further investigation.
