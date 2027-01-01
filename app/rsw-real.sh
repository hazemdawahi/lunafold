set -u
mkdir -p /tmp/real && cd /tmp/real
get() { curl -sSfL --max-time 120 ${3:+-r 0-$3} -o "$1" "$2" || echo "NOT FETCHED $1"; }
H=https://huggingface.co
for m in google-t5/t5-small FacebookAI/xlm-roberta-base openai-community/gpt2 google-bert/bert-base-uncased intfloat/multilingual-e5-small Qwen/Qwen2.5-0.5B sentence-transformers/all-MiniLM-L6-v2 TinyLlama/TinyLlama-1.1B-Chat-v1.0 google/flan-t5-small BAAI/bge-m3 EleutherAI/pythia-70m HuggingFaceTB/SmolLM2-135M; do
  n=$(echo $m | tr / _); mkdir -p $n
  for f in tokenizer.json tokenizer_config.json vocab.json config.json merges.txt special_tokens_map.json; do get $n/$f $H/$m/resolve/main/$f & done; wait
  get $n/model.safetensors $H/$m/resolve/main/model.safetensors 6000000
  get $n/pytorch_model.bin $H/$m/resolve/main/pytorch_model.bin 6000000
  get $n/spiece.model $H/$m/resolve/main/spiece.model 6000000
  get $n/sentencepiece.bpe.model $H/$m/resolve/main/sentencepiece.bpe.model 6000000
done
get qwen.gguf $H/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf 6000000
get tiny.gguf $H/TheBloke/TinyLlama-1.1B-Chat-v1.0-GGUF/resolve/main/tinyllama-1.1b-chat-v1.0.Q4_K_M.gguf 6000000
get mini.onnx $H/sentence-transformers/all-MiniLM-L6-v2/resolve/main/onnx/model.onnx 6000000
G=https://raw.githubusercontent.com
get next-pnpm-lock.yaml $G/vercel/next.js/canary/pnpm-lock.yaml
get vite-pnpm-lock.yaml $G/vitejs/vite/main/pnpm-lock.yaml
get vscode-package-lock.json $G/microsoft/vscode/main/package-lock.json
get babel-yarn.lock $G/babel/babel/main/yarn.lock
get rust-Cargo.lock $G/rust-lang/rust/master/Cargo.lock
get transformers-nb.ipynb $G/huggingface/notebooks/main/examples/text_classification.ipynb
get d2l.ipynb $G/matplotlib/ipympl/main/examples/ipympl.ipynb
get iris.csv $G/mwaskom/seaborn-data/master/diamonds.csv
get words.txt $G/dwyl/english-words/master/words_alpha.txt
get shakespeare.txt $G/karpathy/char-rnn/master/data/tinyshakespeare/input.txt
find . -type f | wc -l
