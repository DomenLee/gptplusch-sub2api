import base64
import hashlib
import struct
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

NAME = sys.argv[1]


def read_exact(stream, count):
    value = b""
    while len(value) < count:
        part = stream.read(count - len(value))
        if not part:
            raise EOFError()
        value += part
    return value


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def do_GET(self):
        if self.path == "/ws":
            key = self.headers["Sec-WebSocket-Key"]
            accept = base64.b64encode(hashlib.sha1(
                (key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()
            ).digest()).decode()
            self.send_response(101)
            self.send_header("Upgrade", "websocket")
            self.send_header("Connection", "Upgrade")
            self.send_header("Sec-WebSocket-Accept", accept)
            self.end_headers()
            self.wfile.flush()
            try:
                while True:
                    header = read_exact(self.rfile, 2)
                    if header[0] & 15 == 8:
                        return
                    length = header[1] & 127
                    if length > 125:
                        return
                    mask = read_exact(self.rfile, 4)
                    data = read_exact(self.rfile, length)
                    data = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
                    reply = NAME.encode() + b":" + data
                    self.wfile.write(struct.pack("BB", 0x81, len(reply)) + reply)
                    self.wfile.flush()
            except (EOFError, OSError):
                return
        if self.path == "/sse":
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Connection", "close")
            self.end_headers()
            self.close_connection = True
            try:
                for i in range(20):
                    self.wfile.write(f"data: {NAME}-{i}\n\n".encode())
                    self.wfile.flush()
                    time.sleep(0.15)
            except OSError:
                pass
            return
        data = NAME.encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(data)))
        if self.path == "/close":
            self.send_header("Connection", "close")
            self.close_connection = True
        self.end_headers()
        self.wfile.write(data)


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
