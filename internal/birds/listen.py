# Runs the BirdNET model over mono float32 samples of 32 kHz from stdin.
# Arguments: model, table of labels, least score. Prints a line of JSON per
# batch: the number of windows done and hits [window, species, name, score].
import csv, json, sys
import numpy as np
import onnxruntime as ort

WINDOW, BATCH = 3 * 32000, 8

model, labels, least = sys.argv[1], sys.argv[2], float(sys.argv[3])
with open(labels, encoding="utf-8", newline="") as f:
    names = [(r["scientific_name"], r["common_name"], r["taxon_group"]) for r in csv.DictReader(f)]
# The model knows insects, frogs, mammals and noises as well.
birds = np.array([group == "Aves" for _, _, group in names])
session = ort.InferenceSession(model, providers=["CPUExecutionProvider"])

done = 0
while raw := sys.stdin.buffer.read(4 * WINDOW * BATCH):
    x = np.nan_to_num(np.frombuffer(raw[: len(raw) // 4 * 4], "<f4"), posinf=0, neginf=0)
    if not len(x):
        break
    n = -(-len(x) // WINDOW)
    x = np.pad(x, (0, n * WINDOW - len(x))).reshape(n, WINDOW).astype(np.float32)
    score = session.run(["predictions"], {"input": x})[0]
    hits = [[done + int(w), names[i][0], names[i][1], round(float(score[w, i]), 3)]
            for w, i in np.argwhere((score >= least) & birds)]
    done += n
    print(json.dumps({"done": done, "hits": hits}), flush=True)
