import pg from "pg";

export const dynamic = "force-dynamic";
const db = new pg.Pool({ connectionString: process.env.DATABASE_URL });

export default async function Page() {
  const { rows } = await db.query("select body from notes order by place <-> '[1,0]' limit 1");
  return <h1>{rows[0].body}</h1>;
}
