// A web app as an agent starts one on a server: a page, a big download and an upload, each with its hash, a download that
// never ends, and a WebSocket that says back what it gets. `/asked` says how many requests and WebSockets reached it.
// usage: node web-app.mjs <port>
import { createHash, randomBytes } from "node:crypto";
import { createServer } from "node:http";
import { WebSocketServer } from "ws";

let asked = 0;
const big = randomBytes(64 * 2 ** 20);
const sha256 = createHash("sha256").update(big).digest("hex");

const server = createServer((req, res) => {
  if (req.url === "/asked") return res.end(String(asked));
  asked++;
  if (req.url === "/download") return res.writeHead(200, { "x-sha256": sha256 }).end(big);
  if (req.url === "/upload") {
    const hash = createHash("sha256");
    req.on("data", (piece) => hash.update(piece)).on("end", () => res.end(hash.digest("hex")));
    return;
  }
  if (req.url === "/endless") {
    const more = () => {
      while (res.write(big.subarray(0, 65536)));
    };
    res.on("drain", more);
    return more();
  }
  res.setHeader("content-type", "text/html").end("<h1>It works</h1>");
});
new WebSocketServer({ server }).on("connection", (ws) => {
  asked++;
  ws.on("message", (said, binary) => ws.send(said, { binary }));
});
server.listen(Number(process.argv[2]), "127.0.0.1");
