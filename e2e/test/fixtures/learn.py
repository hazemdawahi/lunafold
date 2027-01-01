"""Stands for a training in demonstration.test.ts: a step each second, and a checkpoint each fifth one.

    python learn.py

It asks for the graphics card as a training does, and reads settings.json again at each step, as a program does that loads
a part of itself late. It ends when the file finish-learning lies in the home folder, so a slow machine has all the time it
needs, and by itself after ten minutes. Then it writes the model, and a report of what it saw. learned.log in the home
folder, where nothing syncs, has a line for its start, for each step and for its end.
"""
import hashlib
import json
import os
import shutil
import subprocess
import time

HOME = os.path.expanduser("~")


def note(word):
    with open(os.path.join(HOME, "learned.log"), "a", encoding="utf-8") as f:
        f.write(f"{word} {int(time.time() * 1000)}\n")


def write(path, data):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path + ".tmp", "wb") as f:
        f.write(data)
    os.replace(path + ".tmp", path)


note("start")
smi = shutil.which("nvidia-smi")
card = subprocess.run([smi, "-L"], capture_output=True, text=True).stdout.strip() if smi else "no card"
print("trains on", card, flush=True)
seen = []
step = 0
while step < 600 and not os.path.exists(os.path.join(HOME, "finish-learning")):
    step += 1
    time.sleep(1)
    with open("settings.json", encoding="utf-8") as f:
        rate = json.load(f)["rate"]
    if rate not in seen:
        seen.append(rate)
    if step % 5 == 0:
        write(f"outputs/checkpoint-{step}.bin", os.urandom(1024 * 1024))
    note("step")
    print(f"step {step}, rate {rate}", flush=True)
model = os.urandom(3 * 1024 * 1024)
write("outputs/model.bin", model)
report = {"steps": step, "card": card, "rates": seen, "sha256": hashlib.sha256(model).hexdigest()}
write("outputs/report.json", json.dumps(report).encode())
note("end")
