"""files.py DIR: serves DIR at 127.0.0.1:8099, and logs what was fetched to stderr.

`python3 -m http.server` looks up the host name between bind and listen. On a Mac that
can take long, and until then connections hang.
"""
import functools, http.server, socketserver, sys


class Server(socketserver.ThreadingMixIn, socketserver.TCPServer):
    allow_reuse_address = True
    daemon_threads = True


handler = functools.partial(http.server.SimpleHTTPRequestHandler, directory=sys.argv[1])
Server(("127.0.0.1", 8099), handler).serve_forever()
