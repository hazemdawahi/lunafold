const express = require("express");
const { Pool } = require("pg");
const unix = require("unix-dgram");

const db = new Pool({ connectionString: process.env.DATABASE_URL });
const app = express();
app.get("/", async (_req, res) => {
  const { rows } = await db.query("select name from plants order by id limit 1");
  const socket = unix.createSocket("unix_dgram");
  socket.close();
  res.send(`<h1>${rows[0].name}</h1><p>Node ${process.version}</p>`);
});
app.listen(process.env.PORT, "127.0.0.1");
