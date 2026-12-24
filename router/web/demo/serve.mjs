// The demo on this machine as its host serves it: router/web/dist-demo at /demo/, with the headers of site/vercel.json. Every
// other address answers with a line of text. The browser tests use it, and /seen tells them what was asked for.
import { existsSync, readFileSync, statSync } from "node:fs";
import { createServer } from "node:http";
import { extname, join } from "node:path";
import { gzipSync } from "node:zlib";
import { CHECKED, headersFor } from "./folder.mjs";

const TYPES = { ".html": "text/html; charset=utf-8", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" };
// A worker of the same address: it takes its policy from its own answer, as the app's worker for tables does.
const WORKER = "fetch('/seen/worker').then(() => postMessage('open'), () => postMessage('refused'));";

const seen = [];
createServer((req, res) => {
  const path = decodeURIComponent(new URL(req.url, "http://localhost").pathname);
  if (path === "/seen") return res.end(JSON.stringify(seen));
  seen.push(`${req.method} ${path}`);
  const answer = (status, type, body) => {
    const packed = /^(text|image\/svg)/.test(type);
    res.writeHead(status, { ...Object.fromEntries(headersFor(path)), "Content-Type": type, ...(packed && { "Content-Encoding": "gzip" }) }).end(packed ? gzipSync(body) : body);
  };
  if (path === "/demo/worker.js") return answer(200, TYPES[".js"], WORKER);
  if (!/^\/demo(\/|$)/.test(path)) return answer(200, "text/plain", "Not part of the demo.");
  let file = join(CHECKED, path.slice("/demo".length));
  if (existsSync(file) && statSync(file).isDirectory()) file = join(file, "index.html");
  if (!file.startsWith(CHECKED) || !existsSync(file)) return answer(404, "text/plain", "Not found.");
  answer(200, TYPES[extname(file)] ?? "application/octet-stream", readFileSync(file));
}).listen(Number(process.env.LF_MOCK_PORT ?? 18510), "127.0.0.1");
