# Remove Lunafold

> **Status.** Works today in the early version. The beta adds one command that removes everything.

Remove Lunafold from your computer, your server and your Cloudflare account; your folder stays.

Uninstall removes Lunafold from the computer you run it on. It also prints the commands that remove the rest, with
your own names filled in: keep that output for steps 3 and 4. Do the four steps in their order.

## 1. Check that your work synced

Step 4 deletes your hub, with your synced files and their history. So first open the file you changed last in the web
app on your phone, and check that it shows your change. The web app is the proof: `lunafold status` can read `idle`
while changes still wait.

## 2. On your computer

From the root of your copy of the Lunafold repository, run one of these two commands. It asks first: answer yes.

```sh
# early version: remove Lunafold, keep its settings
node setup/dist/cli.js uninstall
```

```sh
# early version: remove Lunafold and all of ~/.lunafold
node setup/dist/cli.js uninstall --purge
```

Both stop Lunafold's background program. They remove the `lunafold` command, its line in your shell profile, its
hooks in Claude Code's settings, and the Claude Code adapter that setup installed. Your folder stays. Without
`--purge`, the rest of `~/.lunafold` stays too: your settings, the background program's state and its logs.

Then delete this computer's token from the macOS Keychain:

```sh
# delete this Mac's token
security delete-generic-password \
  -s lunafold -a device-token
```

## 3. On your server

Sign in to your server, for example over SSH, and run these commands there. They stop and remove the container, then
delete its data and its settings.

```sh
# on the server: stop and remove the container
docker compose --project-directory ~/.lunafold \
  -f ~/.lunafold/compose.yaml down
# on the server: delete its data
docker volume rm lunafold-data
# on the server: delete its settings
rm ~/.lunafold/machine.env ~/.lunafold/compose.yaml
```

Without Docker Compose, use these two commands in place of the first one:

```sh
# on the server, without Compose: stop the container
docker stop -t 30 lunafold-machine
# on the server, without Compose: remove it
docker rm lunafold-machine
```

## 4. In Cloudflare

These two steps delete your hub, your synced files and their history.

1. Delete your hub. If setup signed you out of Cloudflare at its end, sign in again first:

   ```sh
   # sign in to Cloudflare, in your browser
   npx wrangler login
   # delete your hub
   npx wrangler delete --name <worker-name>
   ```

   `<worker-name>` is your hub's name in Cloudflare: `lunafold`, unless you chose another in setup.
2. In the Cloudflare dashboard, open R2, then the bucket `lunafold-<id>` that uninstall named. Empty the bucket,
   then delete it.

## In the beta

One command removes everything: Lunafold on your computer, your hub, its storage and your server's container. It warns
you first when changes have not synced.

```sh
# beta: remove everything
npx lunafold uninstall
```

## Next

- [Questions](https://lunafold-snowy.vercel.app/docs/faq.md): short answers about Lunafold.
