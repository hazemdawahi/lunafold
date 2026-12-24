import psycopg
from flask import Flask

app = Flask(__name__)


@app.get("/")
def first():
    with psycopg.connect() as db:
        return db.execute("select title from books order by id limit 1").fetchone()[0]
