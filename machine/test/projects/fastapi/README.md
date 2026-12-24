# Tasks, with FastAPI and Postgres

uv, Python 3.14 or later, and Postgres on a port of its own.

## First time

```sh
uv run python migrate.py
```

## Start

```sh
uv run uvicorn main:app --port 8004
```

http://127.0.0.1:8004/ shows `Water the ferns`.
