package agentstate

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func randomText(seed int64, n int) string {
	const all = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	r, b := rand.New(rand.NewSource(seed)), make([]byte, n)
	for i := range b {
		b[i] = all[r.Intn(len(all))]
	}
	return string(b)
}

func keyBlock(kind string, lines int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "-----BEGIN %sPRIVATE KEY-----\n", kind)
	for i := range lines {
		b.WriteString(randomText(int64(100+i), 64) + "\n")
	}
	fmt.Fprintf(&b, "-----END %sPRIVATE KEY-----\n", kind)
	return b.String()
}

func jsonFile(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b) + "\n"
}

// keyFiles are key files as programs write them, with invented values.
func keyFiles() map[string]string {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	kube := "apiVersion: v1\nkind: Config\nclusters:\n- cluster:\n    certificate-authority-data: " + b64(strings.Repeat("ca", 300)) + "\n    server: https://10.0.0.1:6443\n  name: gpu\nusers:\n- name: admin\n  user:\n    client-certificate-data: " +
		b64(strings.Repeat("crt", 200)) + "\n    client-key-data: " + b64(keyBlock("RSA ", 12)) + "\n"
	kubeToken := "apiVersion: v1\nkind: Config\nusers:\n- name: admin\n  user:\n    token: " + randomText(7, 60) + "\n"
	account := jsonFile(map[string]string{"type": "service_account", "project_id": "search-model", "private_key_id": strings.ToLower(randomText(3, 40)), "private_key": keyBlock("", 24),
		"client_email": "train@search-model.iam.gserviceaccount.com", "token_uri": "https://oauth2.googleapis.com/token"})
	return map[string]string{
		"service-account.json":       account,
		"gcp-key.json":               account,
		"search-model-3f2a1b9c.json": account,
		"application_default.json":   jsonFile(map[string]string{"client_id": "764086051850-x.apps.googleusercontent.com", "client_secret": "GOC" + "SPX-" + randomText(4, 28), "refresh_token": "1" + "//0" + randomText(5, 90), "type": "authorized_user"}),
		"azure-sp.json":              jsonFile(map[string]string{"appId": "0b1f7a52-4c7a-4d0e-9d8e-1f2a3b4c5d6e", "password": randomText(6, 40), "tenant": "9b1f7a52-4c7a-4d0e-9d8e-1f2a3b4c5d6e"}),
		"aws-keys.csv":               "User name,Access key ID,Secret access key\ntrain," + "AK" + "IA" + strings.ToUpper(randomText(8, 16)) + "," + randomText(9, 40) + "\n",
		"accessKeys.csv":             "Access key ID,Secret access key\n" + "AK" + "IA" + strings.ToUpper(randomText(8, 16)) + "," + randomText(9, 40) + "\n",
		".terraformrc":               "credentials \"app.terraform.io\" {\n  token = \"" + randomText(10, 14) + ".atlasv1." + randomText(11, 67) + "\"\n}\n",
		"credentials.tfrc.json":      jsonFile(map[string]any{"credentials": map[string]any{"app.terraform.io": map[string]string{"token": randomText(10, 14) + ".atlasv1." + randomText(11, 67)}}}),
		"terraform.tfstate":          jsonFile(map[string]any{"version": 4, "resources": []any{map[string]any{"type": "aws_db_instance", "instances": []any{map[string]any{"attributes": map[string]string{"password": randomText(12, 24)}}}}}}),
		"terraform.tfvars":           "region = \"us-east-1\"\ndb_password = \"" + randomText(12, 24) + "\"\n",
		"kubeconfig":                 kube,
		"config":                     kube,
		"cluster.yaml":               kube,
		"admin.conf":                 kubeToken,
		".kube/config":               kube,
		".npmrc":                     "//registry.npmjs.org/:_authToken=" + "npm" + "_" + randomText(13, 36) + "\n",
		".yarnrc.yml":                "npmAuthToken: \"" + "npm" + "_" + randomText(13, 36) + "\"\n",
		".pypirc":                    "[pypi]\nusername = __token__\npassword = " + "pypi" + "-" + randomText(14, 100) + "\n",
		".netrc":                     "machine api.wandb.ai\n  login user\n  password " + strings.ToLower(randomText(15, 40)) + "\n",
		".docker/config.json":        jsonFile(map[string]any{"auths": map[string]any{"ghcr.io": map[string]string{"auth": b64("train:" + randomText(16, 36))}}}),
		"docker.json":                jsonFile(map[string]any{"auths": map[string]any{"ghcr.io": map[string]string{"auth": b64("train:" + randomText(16, 36))}}}),
		"id_ed25519":                 keyBlock("OPENSSH ", 6),
		"deploy_key":                 keyBlock("OPENSSH ", 6),
		"gpu-box":                    keyBlock("OPENSSH ", 6),
		"mykey.txt":                  keyBlock("RSA ", 25),
		"server.pem":                 keyBlock("EC ", 4),
		"env":                        "OPENAI_API_KEY=" + "sk" + "-proj-" + randomText(17, 60) + "\n",
		"env.sh":                     "export HF_TOKEN=" + "hf" + "_" + randomText(18, 34) + "\n",
		"token":                      "hf" + "_" + randomText(18, 34) + "\n",
		"apikey.txt":                 randomText(19, 43) + "\n",
		"config.yaml":                "model: base\nwandb_api_key: " + strings.ToLower(randomText(15, 40)) + "\n",
		"run.log":                    "step 1\nusing key " + "sk" + "-ant-api03-" + randomText(20, 80) + "\nstep 2\n",
		"notebook.ipynb":             jsonFile(map[string]any{"cells": []any{map[string]any{"cell_type": "code", "source": []string{"import os\n", "os.environ['OPENAI_API_KEY'] = '" + "sk" + "-proj-" + randomText(17, 60) + "'\n"}}}, "nbformat": 4}),
		"db.txt":                     "postgres://" + "train:" + randomText(21, 20) + "@db.example.com:5432/app\n",
		"signing.json":               jsonFile(map[string]string{"kty": "EC", "crv": "P-256", "x": randomText(22, 43), "y": randomText(23, 43), "d": randomText(24, 43)}),
		"keys.json":                  `{"keys":[{"kty":"oct","alg":"HS256","k":"` + randomText(25, 43) + `"}]}`,
		"pg.conf":                    "# the database of the runs\n*:*:*:train:hunter2\n",
		"pgpass.conf":                "db.internal:5432:runs:train:hunter2\r\n",
		"deploy.txt":                 "PuTTY-User-Key-File-3: ssh-ed25519\nEncryption: none\nComment: gpu\nPublic-Lines: 2\n" + randomText(26, 64) + "\nPrivate-Lines: 1\n" + randomText(27, 48) + "\n",
		"ta.txt":                     "#\n# 2048 bit OpenVPN static key\n#\n-----BEGIN OpenVPN Static key V1-----\n" + strings.Repeat("0a1b2c3d", 4) + "\n-----END OpenVPN Static key V1-----\n",
		"late.log":                   strings.Repeat("step 1 loss 0.5\n", 100_000) + "using key " + "sk" + "-ant-api03-" + randomText(20, 80) + "\n",
		"layer.tar":                  "etc/key\x00\x00\x00" + keyBlock("RSA ", 25) + "\x00\x00\x00",
		"copy.bin":                   "\x00\x01" + "-----BEGIN CERTIFICATE-----\n" + randomText(88, 64) + "\n-----END CERTIFICATE-----\n" + keyBlock("", 24) + "\x00",
	}
}

// plainFiles are ordinary results.
func plainFiles() map[string]string {
	vocab := map[string]int{}
	for i := range 4000 {
		vocab[randomText(int64(1000+i), 1+i%14)] = i
	}
	for i, w := range []string{"token", "secret", "password", "Ġapi_key", "Bearer", "-----BEGIN", "PRIVATE", "sk-", "hf_"} {
		vocab[w] = 9000 + i
	}
	tokenizer := jsonFile(map[string]any{"version": "1.0", "added_tokens": []any{map[string]any{"id": 0, "content": "<|endoftext|>", "special": true}},
		"model": map[string]any{"type": "BPE", "unk_token": "<unk>", "vocab": vocab, "merges": []string{"t o", "to ken", "se cret"}}})
	lock := map[string]any{}
	for i := range 200 {
		lock[fmt.Sprintf("node_modules/p%d", i)] = map[string]string{"version": "1.0.0", "resolved": fmt.Sprintf("https://registry.npmjs.org/p%d/-/p%d-1.0.0.tgz", i, i), "integrity": "sha512-" + base64.StdEncoding.EncodeToString([]byte(randomText(int64(i), 64)))}
	}
	var csv strings.Builder
	csv.WriteString("step,loss,token_acc,run\n")
	for i := range 500 {
		fmt.Fprintf(&csv, "%d,%.6f,%.4f,%s\n", i, 1/float64(i+1), .5, strings.ToLower(randomText(int64(i), 8)))
	}
	// The normalizer of a SentencePiece model is one long text in base64, and a picture in a notebook is another one. The beginnings of
	// keys come in them by chance.
	picture := randomText(61, 2000) + "/" + "EA" + "AI" + randomText(62, 200) + "/" + randomText(63, 2000) + "+" + "AS" + "IA" + strings.ToUpper(randomText(64, 16)) + randomText(65, 2000)
	head := `{"model.embed_tokens.weight":{"dtype":"F32","shape":[32000,4096],"data_offsets":[0,524288000]},"__metadata__":{"format":"pt"}}`
	return map[string]string{
		"tokenizer.json":          tokenizer,
		"spiece.json":             jsonFile(map[string]any{"normalizer": map[string]any{"type": "Precompiled", "precompiled_charsmap": picture + "=="}, "model": map[string]any{"type": "Unigram", "vocab": []any{[]any{"<pad>", 0.0}}}}),
		"plot.ipynb":              jsonFile(map[string]any{"cells": []any{map[string]any{"cell_type": "code", "outputs": []any{map[string]any{"data": map[string]string{"image/png": picture + "\n"}}}}}, "nbformat": 4}),
		"jwks.json":               jsonFile(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "1", "e": "AQAB", "n": randomText(66, 342)}}}),
		"ports.txt":               "postgres:5432:tcp:0.0.0.0:5432\ndb:5432:runs:train:password\nhost:port:database:user:secret\nnobody:*:-2:-2:nobody:/var/empty:/usr/bin/false\n",
		"vocab.json":              jsonFile(vocab),
		"tokenizer_config.json":   jsonFile(map[string]any{"bos_token": "<s>", "eos_token": "</s>", "pad_token": "<pad>", "add_bos_token": true, "tokenizer_class": "LlamaTokenizer", "model_max_length": 4096}),
		"special_tokens_map.json": jsonFile(map[string]any{"bos_token": "<s>", "eos_token": map[string]any{"content": "</s>", "lstrip": false}, "unk_token": "<unk>"}),
		"generation_config.json":  jsonFile(map[string]any{"bos_token_id": 1, "eos_token_id": 2, "max_new_tokens": 512, "temperature": 0.7}),
		"config.json":             jsonFile(map[string]any{"architectures": []string{"LlamaForCausalLM"}, "hidden_size": 4096, "num_attention_heads": 32, "attn_implementation": "sdpa"}),
		"metrics.csv":             csv.String(),
		"model.safetensors":       "\x7e\x00\x00\x00\x00\x00\x00\x00" + head + strings.Repeat("\x00\x3f\x80\xbf\x10", 2000),
		"plot.png":                "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR" + randomText(77, 5000),
		"package-lock.json":       jsonFile(map[string]any{"lockfileVersion": 3, "packages": lock}),
		"train.log":               "step 1 loss 0.5 tokens/s 1200\nauthenticated as train\npassword prompt skipped\n",
		"requirements.txt":        "torch==2.5.0 --hash=sha256:" + strings.Repeat("0a1b2c3d", 8) + "\n",
		"adapter_config.json":     jsonFile(map[string]any{"peft_type": "LORA", "r": 16, "target_modules": []string{"q_proj", "v_proj"}, "revision": nil}),
		"trainer_state.json":      jsonFile(map[string]any{"global_step": 500, "num_input_tokens_seen": 1200000, "log_history": []any{map[string]any{"loss": .5, "step": 1}}}),
		"cert.crt":                "-----BEGIN CERTIFICATE-----\n" + randomText(88, 64) + "\n-----END CERTIFICATE-----\n",
		"README.md":               "Set OPENAI_API_KEY in your .env file. Example: OPENAI_API_KEY=your-key-here\n",
	}
}

// A model that comes without one of its files is worse than a rare key that comes: of bytes that are no text nothing is held back by chance.
func TestHoldsKeyInTheBytesOfAModel(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	piece := make([]byte, contract.RunResultKeyBytes) // as much as is looked at of one file
	for i := range 50 {                               // 200 MB
		r.Read(piece)
		if HoldsKey("out/model.bin", string(piece)) {
			t.Fatalf("piece %d of random bytes looks like a key", i)
		}
	}
	for i := range 20_000 { // small ones, of which many have no zero byte
		part := piece[i*200 : i*200+1+i%200]
		if HoldsKey("out/state.bin", string(part)) {
			t.Fatalf("%q looks like a key", part)
		}
	}
	// What each kind of file begins with, its words, and the weights behind them. The words are those that the short forms look for.
	words := "token secret password api_key=abcdefgh12345678 Bearer abcdefgh12345678 " + "AK" + "IA" + strings.ToUpper(randomText(8, 16)) + " -----BEGIN RSA PRIVATE KEY-----"
	r.Read(piece)
	for name, head := range map[string]string{
		"model.safetensors": "\x80\x00\x00\x00\x00\x00\x00\x00" + `{"lm_head.token_key":{"dtype":"F16","shape":[2,4],"data_offsets":[0,16]},"__metadata__":{"note":"` + words + `"}}`,
		"optimizer.pkl":     "\x80\x04\x95\x10\x00\x00\x00\x00\x00\x00\x00}\x94(\x8c\x05token\x94\x8c\x08" + words + "\x94u.",
		"pytorch_model.bin": "PK\x03\x04\x00\x00\x08\x08\x00\x00archive/data.pkl" + words,
		"weights.npy":       "\x93NUMPY\x01\x00v\x00{'descr': '<f4', 'fortran_order': False, 'shape': (1000,), }" + words + "\n",
		"model.gguf":        "GGUF\x03\x00\x00\x00" + "tokenizer.ggml.tokens" + words,
	} {
		if HoldsKey("out/"+name, head+string(piece)) {
			t.Errorf("%s is held back", name)
		}
	}
}

func TestHoldsKey(t *testing.T) {
	for name, text := range keyFiles() {
		// One that is alone in its file could be the id of a run as well.
		if want := name != "apikey.txt"; HoldsKey("p/out/"+name, text) != want {
			t.Errorf("%s: a key in it: %v", name, !want)
		}
	}
	for name, text := range plainFiles() {
		if HoldsKey("p/out/"+name, text) {
			t.Errorf("%s: an ordinary result is held back", name)
		}
	}
	key := "sk" + "-proj-" + randomText(17, 60)
	for name, c := range map[string]struct {
		text string
		want bool
	}{
		"a.env.txt":      {"OPENAI_API_KEY=your-key-here\nHF_TOKEN=xxx\nTOKEN=<token>\nAPI_KEY=changeme\nDB_PASSWORD=\n", false},
		"aws.txt":        {"aws_access_key_id = " + "AK" + "IA" + "IOSFODNN7EXAMPLE\n", false},
		"b.env.txt":      {"OPENAI_API_KEY=your-key-here\nOTHER_API_KEY=" + key + "\n", true},
		"README.md":      {"api_key: my-own-short-1\n", false},
		"NOTES.md":       {"the key is " + key + "\n", true},
		"empty.json":     {"", false},
		"pnpm-lock.yaml": {"    resolution: {integrity: sha512-" + "AI" + "za" + randomText(18, 82) + "==}\n", false},
		"yarn.lock":      {"\"@babel/code-frame@npm:^7.0.0\":\n  dependencies:\n    js-tokens: \"npm:^4.0.0\"\n", false},
		"deps-lock.yaml": {"  strip-literal@2.1.1:\n    dependencies:\n      js-tokens: 9.0.1(@types/node@20.17.7(patch_hash=" + strings.Repeat("0a1b2c3d", 8) + "))\n", false},
		"maps.json":      {`{"key": "` + "AI" + "za" + randomText(19, 35) + "\"}\n", true},
	} {
		if got := HoldsKey(name, c.text); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
