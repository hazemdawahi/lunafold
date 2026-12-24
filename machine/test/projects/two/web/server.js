import Fastify from "fastify";

const app = Fastify();
app.get("/", async () => {
  const answer = await fetch("http://127.0.0.1:8008/");
  if (!answer.ok) throw new Error(`the api said ${answer.status}`);
  return `<h1>${await answer.text()}</h1>`;
});
app.listen({ host: "127.0.0.1", port: 3008 });
