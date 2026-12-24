import pg from "pg";

const db = new pg.Client({ connectionString: process.env.DATABASE_URL });
await db.connect();
await db.query("create extension vector");
await db.query("create table notes (id serial primary key, body text not null, place vector(2) not null)");
await db.query("insert into notes (body, place) values ('Buy soil', '[1,0]'), ('Call Sam', '[0,1]')");
await db.end();
