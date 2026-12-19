import base64
import os
import socket


def connect(host, port):
    s = socket.create_connection((host, port), timeout=15)
    f = s.makefile("rb")
    key = base64.b64encode(os.urandom(16)).decode()
    s.sendall((f"GET /ws HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\n"
               f"Connection: Upgrade\r\nSec-WebSocket-Version: 13\r\n"
               f"Sec-WebSocket-Key: {key}\r\n\r\n").encode())
    assert b"101" in f.readline()
    while f.readline() != b"\r\n":
        pass
    return s, f


def echo(ws):
    s, f = ws
    mask, value = b"abcd", b"probe"
    s.sendall(bytes([0x81, 0x80 | len(value)]) + mask + bytes(
        b ^ mask[i % 4] for i, b in enumerate(value)))
    header = f.read(2)
    assert len(header) == 2 and header[0] & 15 == 1, header
    return f.read(header[1] & 127).decode()
