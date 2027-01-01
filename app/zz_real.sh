#!/bin/bash
# Public files of the kind that a command writes, for the look at results.
set -u
D=$(mktemp -d); mkdir -p $D/one $D/repos $D/npm
get() { curl -sfL --max-time 60 -o "$D/one/$1" "$2" || echo "not got: $1"; }
H=https://huggingface.co
for m in openai-community/gpt2 google-bert/bert-base-uncased Qwen/Qwen2.5-0.5B-Instruct HuggingFaceTB/SmolLM2-135M-Instruct google-t5/t5-small FacebookAI/xlm-roberta-base EleutherAI/pythia-70m microsoft/phi-2 openai/whisper-tiny sentence-transformers/all-MiniLM-L6-v2; do
  for f in tokenizer.json tokenizer_config.json special_tokens_map.json config.json vocab.json vocab.txt merges.txt generation_config.json README.md preprocessor_config.json added_tokens.json; do
    get "$(echo $m | tr / _)_$f" $H/$m/resolve/main/$f 2>/dev/null >/dev/null
  done
done
G=https://raw.githubusercontent.com
get next-pnpm-lock.yaml $G/vercel/next.js/canary/pnpm-lock.yaml
get vite-pnpm-lock.yaml $G/vitejs/vite/main/pnpm-lock.yaml
get vscode-package-lock.json $G/microsoft/vscode/main/package-lock.json
get npm-package-lock.json $G/npm/cli/latest/package-lock.json
get babel-yarn.lock $G/babel/babel/main/yarn.lock
get react-yarn.lock $G/facebook/react/main/yarn.lock
get uv.lock $G/astral-sh/uv/main/uv.lock
get uv-Cargo.lock $G/astral-sh/uv/main/Cargo.lock
get rust-Cargo.lock $G/rust-lang/rust/master/Cargo.lock
get poetry.lock $G/python-poetry/poetry/main/poetry.lock
get k8s-go.sum $G/kubernetes/kubernetes/master/go.sum
get rails-Gemfile.lock $G/rails/rails/main/Gemfile.lock
get airflow-uv.lock $G/apache/airflow/main/uv.lock
for v in react-dom@18.3.1/umd/react-dom.production.min.js vue@3.5.13/dist/vue.global.prod.js three@0.170.0/build/three.module.js plotly.js-dist-min@2.35.2/plotly.min.js d3@7.9.0/dist/d3.min.js firebase@10.14.1/firebase-auth.js mermaid@11.4.0/dist/mermaid.min.js monaco-editor@0.52.0/min/vs/editor/editor.main.js swagger-ui-dist@5.18.2/swagger-ui-bundle.js chart.js@4.4.6/dist/chart.umd.js aws-sdk@2.1692.0/dist/aws-sdk.min.js; do
  get "$(echo $v | tr /@ __)" https://unpkg.com/$v
done
clone() { git clone -q --depth 1 https://github.com/$1 $D/repos/$(basename $1) 2>/dev/null || echo "not got: $1"; }
clone logpai/loghub & clone jakevdp/PythonDataScienceHandbook & clone pytorch/tutorials & clone huggingface/notebooks & clone openai/human-eval & clone openai/grade-school-math & clone fivethirtyeight/data & clone tatsu-lab/stanford_alpaca & clone wandb/examples & clone mlflow/mlflow & wait
cd $D/npm && npm init -y >/dev/null && npm install --no-audit --no-fund --ignore-scripts next@15 vite@6 webpack@5 eslint@9 typescript@5 playwright-core stripe firebase @aws-sdk/client-s3 googleapis >/dev/null 2>&1; cd - >/dev/null
echo "files: $(find $D -type f -not -path '*/.git/*' | wc -l)"
cd "$(dirname "$0")" && ATTACK_DIR=$D go test -count=1 -v -run 'TestZRealFiles' ./internal/agentstate | grep -E 'ATTACK|^(ok|FAIL|---)' | cut -c1-330
