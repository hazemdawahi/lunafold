import netifaces
from flask import Flask

from store import store

app = Flask(__name__)


@app.get("/")
def hello():
    return f"{store.get('hello')}, on {', '.join(netifaces.interfaces())}"
