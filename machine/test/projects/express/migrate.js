const { Client } = require("pg");

async function main() {
  const db = new Client({ connectionString: process.env.DATABASE_URL });
  await db.connect();
  await db.query("create table plants (id serial primary key, name text not null)");
  await db.query("insert into plants (name) values ('Monstera')");
  await db.end();
}
main();
