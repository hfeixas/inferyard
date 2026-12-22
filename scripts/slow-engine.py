"""A pretend model server for service-test.sh: slow-engine.py PORT. Asked to "go on" it writes for eight seconds."""
import json, sys, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Engine(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def say(self, status, what):
        data = json.dumps(what).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        ok = self.path == "/v1/models"
        self.say(200 if ok else 404, {"object": "list", "data": [{"id": "slow-model", "object": "model"}]} if ok else {})

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path != "/v1/chat/completions":
            return self.say(404, {})
        if b"messages" not in body:
            return self.say(400, {"error": {"message": "messages is missing"}})
        if b"go on" not in body:
            return self.say(200, {"choices": [{"index": 0, "message": {"role": "assistant", "content": "quick"}, "finish_reason": "stop"}], "usage": {"prompt_tokens": 5, "completion_tokens": 1}})
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()
        for i in range(41):
            last = i == 40
            piece = {"choices": [{"index": 0, "delta": {"content": "last" if last else f"{i} "}, "finish_reason": "stop" if last else None}]}
            self.wfile.write(f"data: {json.dumps(piece)}\n\n".encode())
            self.wfile.flush()
            time.sleep(0.2)
        self.wfile.write(b"data: [DONE]\n\n")
        self.close_connection = True


ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Engine).serve_forever()
