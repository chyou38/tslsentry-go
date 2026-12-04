#!/usr/bin/env python3
"""Minimal DuckDNS GET without SNI, for networks that reset TLS naming duckdns.org.

Prints the response body like curl, so acme.sh's dns_duckdns hook can use it through
a curl shim. The certificate chain is still verified against the system CAs and the
certificate names are checked manually because SNI is intentionally omitted.
"""
import socket
import ssl
import sys

HOST = "www.duckdns.org"


def duckdns_get(query, timeout=15):
    context = ssl.create_default_context()
    context.check_hostname = False
    error = OSError("no address for " + HOST)
    for *_, address in socket.getaddrinfo(HOST, 443, socket.AF_INET, socket.SOCK_STREAM):
        try:
            with socket.create_connection(address[:2], timeout) as raw, \
                    context.wrap_socket(raw, server_hostname=None) as tls:
                names = {value for kind, value in tls.getpeercert().get("subjectAltName", ()) if kind == "DNS"}
                if not names & {HOST, "*.duckdns.org"}:
                    raise ssl.SSLCertVerificationError("certificate is not for " + HOST)
                tls.sendall(f"GET /update?{query} HTTP/1.0\r\nHost: {HOST}\r\nConnection: close\r\n\r\n".encode())
                data = b""
                while chunk := tls.recv(4096):
                    data += chunk
            head, _, body = data.partition(b"\r\n\r\n")
            if head.split(b" ", 2)[1:2] != [b"200"]:
                raise OSError("DuckDNS HTTP " + head[:32].decode(errors="replace"))
            return body
        except OSError as failed:
            error = failed
    raise error


if __name__ == "__main__":
    try:
        sys.stdout.buffer.write(duckdns_get(sys.argv[1] if len(sys.argv) > 1 else ""))
    except OSError as error:
        sys.exit(f"duckdns: {type(error).__name__}")
