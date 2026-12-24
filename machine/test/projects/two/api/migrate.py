import psycopg
from dotenv import load_dotenv

load_dotenv()
with psycopg.connect() as db:
    db.execute("create table books (id serial primary key, title text not null)")
    db.execute("insert into books (title) values ('The Overstory')")
