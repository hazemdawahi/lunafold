import asyncio

import asyncpg

from settings import Settings


async def main():
    db = await asyncpg.connect(**Settings().address())
    await db.execute("create table tasks (id serial primary key, title text not null)")
    await db.execute("insert into tasks (title) values ('Water the ferns')")
    await db.close()


asyncio.run(main())
