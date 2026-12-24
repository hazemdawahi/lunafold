import asyncpg
from fastapi import FastAPI

from settings import Settings

app = FastAPI()


@app.get("/")
async def first():
    db = await asyncpg.connect(**Settings().address())
    try:
        return {"title": await db.fetchval("select title from tasks order by id limit 1")}
    finally:
        await db.close()
