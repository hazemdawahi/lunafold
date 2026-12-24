import os

import redis
from dotenv import load_dotenv

load_dotenv()
store = redis.Redis.from_url(os.environ["REDIS_URL"], decode_responses=True)
