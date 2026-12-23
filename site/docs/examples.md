# Examples

Five ways to use more than one machine, each in a few steps.

## Run 500 tests on a big server

1. Tap the machine at the top of your session, and pick gpu-box, a server with 32 CPUs.
2. Ask: "Run all the tests, and fix what fails."
3. Claude reaches its usage limit halfway? The tests go on. [Switch to Codex](https://lunafold-snowy.vercel.app/docs/agents.md), and write "Go on". It reads
   what failed, and fixes it.

## Render a video in Blender

1. Build the scene on your laptop.
2. Move the session to a server with a GPU, and ask: "Render scene.blend as a video."
3. Close your laptop. Claude installs Blender there if it's missing, and the render [goes on by itself](https://lunafold-snowy.vercel.app/docs/jobs.md).
4. Open your laptop again. The video is in your project.

## Train an AI on a server with a GPU

1. Write the training script with Codex, and try it on a small sample on your laptop.
2. Move the session to gpu-box, and ask: "Train on the full dataset."
3. Keep your laptop open until your phone says that the dataset has arrived. Then close it.
4. Your phone rings when the training ends. Ask: "How good is the result?"

## Build an iPhone app from a Windows laptop

1. Write the app on your laptop. To build it you need Xcode, and that runs only on a Mac.
2. [Add a Mac](https://lunafold-snowy.vercel.app/docs/machines.md) that stays on, such as a Mac mini.
3. Move the session there, and ask: "Build the app, and fix the errors."
4. Move it back to your laptop. The fixes are in your files already.

## A week between a laptop and a desktop

1. **Monday,** on the train: you start a change on your laptop, and close it halfway.
2. **Tuesday,** at your desk: move the session to your desktop. The half-done change is there, without a commit.
3. **Thursday,** on the sofa: move it back. The desktop goes on with the build it started.
4. **Friday:** commit and push once, from the computer you're at.

## Next

- [Jobs keep running](https://lunafold-snowy.vercel.app/docs/jobs.md): how tests, renders and training outlast the agent.
- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): another computer, or a server with a GPU.
