# Security policy

scanhub accepts untrusted input over the network and hands it to scanner
processes, so reports about isolation, authentication and input handling
are especially welcome.

## Supported versions

Only the latest release and the `main` branch receive fixes.

## Reporting a vulnerability

Please **do not open a public issue** for a vulnerability. Report it
privately through GitHub's
[private vulnerability reporting](https://github.com/roei10101/scanhub/security/advisories/new)
("Report a vulnerability" on the Security tab).

Useful details:

- the scanhub version (`scanhub version`) or commit;
- the request that triggers the problem (with tokens redacted);
- what you expected and what happened, plus the matching log lines.

You can expect an acknowledgement within a week. Once a fix is released, the
advisory is published with credit to the reporter unless you prefer otherwise.

## In scope

- reading or changing another user's scans, or using the API without a valid token;
- token forgery, or accepting a token after it expired;
- scan input that reaches the scanner as a flag, a file path or a shell
  command instead of data;
- making the worker connect to a host the operator did not configure;
- a crash, hang or unbounded memory use in the API or worker caused by a request.

Findings in toolsentry or injecteval themselves belong in their own
repositories.
