"""A provider for smoke.sh with an OpenAI-compatible API."""
import http.server
import json
import sys


class Handler(http.server.BaseHTTPRequestHandler):
    def answer(self, body):
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        self.answer({"data": [{"id": "big"}]})

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        message = {"role": "assistant", "content": "hello from the provider"}
        self.answer({"id": "1", "object": "chat.completion", "model": "big", "usage": {"prompt_tokens": 5, "completion_tokens": 2},
                     "choices": [{"index": 0, "message": message, "finish_reason": "stop"}]})

    def log_message(self, *args):
        pass


http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
