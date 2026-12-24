# Books, one repository with two parts

`web/` is Node with npm, `api/` is Python with Poetry and Postgres.

## First time

```sh
(cd api && poetry run python migrate.py)
```

## Start

```sh
(cd api && poetry run flask run --port 8008) &
(cd web && npm start)
```

http://127.0.0.1:3008/ shows `The Overstory`.
