# Power: stopping and starting an own machine

Implemented by: A3 (`app/internal/runtime/`: `hostfacts`, `hosthelper`, `hoststop`, `machinepower`, `serverpower`,
`wakelan`, `startkey`), B1 (`router/src/control/startkey/`, `router/src/control/power/`), C1 (`deploy/host/`).
Protocol v1. Limits are config.md §9 names, decisions are in DECISIONS.md §53 and §76, and the public pages behind
every provider fact are in §9.

An own machine (machine.md §6) is a server that the owner rents or keeps at home. Lunafold may stop it and start it
again, and only when the owner asks. It never creates, resizes or deletes a server.

§1 to §9 define the pieces, §10 to §14 how they work together, and modes.md §8.1 what its sessions do meanwhile. Where
one side is older and knows nothing of this, the server is always on, as before (§14).

## 1. What a host is

`lunafold runner facts`, in the machine image, finds out where the host runs. It is made for one run per install or
update, on the host, before the machine's container starts:

```sh
docker run --rm --network host --cap-add NET_ADMIN --entrypoint lunafold <image> runner facts --env
```

- It prints HostFacts (§1.4) as JSON. With `--env` it prints two lines for `machine.env` instead:
  `LUNAFOLD_HOST_FACTS=<the JSON as base64url, no padding>` and `LUNAFOLD_HOST_POWEROFF=no|yes|wakes:<card>` (§6.1).
  What it cannot read is left out, and it still exits 0.
- Two flags tell it what a container cannot see. `--docker-at-boot`: Docker starts with this server (§1.5).
  `--at-home`: a laptop of the owner's has seen the server on its own network (§1.3).
- **The host's network**, because a container's own network has neither the host's card nor AWS's token answer, which
  travels one hop. `NET_ADMIN` is only for reading the card's Wake-on-LAN setting; without it `wake` is `unknown`.
- **The host's own files first.** The files in `/sys/class/dmi/id` name the provider. Only then is that provider's
  metadata service asked. Any other host gets no request at all.
- **Requests** go to `http://169.254.169.254` only, with no proxy, follow no redirect and wait at most
  `hostFactsTimeoutMs` each. One without an answer is sent once more, `hostFactsTimeoutMs` later. At most
  `powerOutputMaxBytes` of an answer are read. Only the paths of §1.1 are read, never a whole tree: user data, startup
  scripts and tokens sit beside them. No answer is logged.
- A value that breaks its pattern (§4.1) is left out.

### 1.1 Providers

| `provider` | The host's files say | Read from its metadata service |
|---|---|---|
| `aws` | `sys_vendor` is `Amazon EC2`, or `/sys/hypervisor/uuid` starts with `ec2`, or `sys_vendor` is `Xen` and `product_uuid` starts with `ec2`, in either case | `PUT /latest/api/token` (`X-aws-ec2-metadata-token-ttl-seconds: 60`), then with `X-aws-ec2-metadata-token`: `/latest/dynamic/instance-identity/document` (`instanceId`, `instanceType`, `region`, `accountId`); below `/latest/meta-data/`: `instance-life-cycle`, `autoscaling/target-lifecycle-state`, and on Xen `block-device-mapping/` |
| `gcp` | `product_name` is `Google Compute Engine`, or `product_serial` starts with `GoogleCloud-` | with `Metadata-Flavor: Google`, below `/computeMetadata/v1/`: `instance/name`, `instance/zone` and `instance/machine-type` (their last part), `project/project-id`, `instance/scheduling/preemptible`, `instance/disks/?recursive=true`, `instance/attributes/created-by` |
| `azure` | `chassis_asset_tag` is `7783-7084-3265-9085-8269-3286-77` | with `Metadata: true` and `?api-version=2021-12-13&format=text`, below `/metadata/instance/compute/`: `resourceId`, `vmSize`, `priority`, `vmScaleSetName`, `storageProfile/osDisk/diffDiskSettings/option`, `storageProfile/resourceDisk/size` |
| `hetzner` | `sys_vendor` is `Hetzner` | `/hetzner/v1/metadata/instance-id` |
| `digitalocean` | `sys_vendor` is `DigitalOcean` | `/metadata/v1/id` |
| `home` | none of these, and §1.3 holds | nothing |
| `other` | anything else | nothing |

- **AWS, without its service:** the id is in `board_asset_tag` and the size in `product_name` too, except on Xen.
- `spot`: AWS says `spot`, Google says `TRUE`, Azure says `Spot` or `Low`.
- `grouped`: AWS answers `autoscaling/target-lifecycle-state` with anything but `Detached`, Google's `created-by` names
  an `instanceGroupManagers` path, or Azure's `vmScaleSetName` is not empty. The group can replace a server that stops,
  so such a machine has no plan (§4).
- `systemDiskLocal`: Azure answers `diffDiskSettings/option` with `Local` (an ephemeral OS disk). Such a server cannot
  be stopped and started again, so it has no plan.
- **A stop never rests on a guess.** When the service gives neither a value nor a `404` for the group, Google's
  `preemptible` or Azure's `diffDiskSettings/option`, `id` is left out too, and with it the plan. At Google `localDisks`
  is then `unknown`.

### 1.2 Disks that a stop erases (`localDisks`)

| `provider` | `yes` | `no` | `unknown` |
|---|---|---|---|
| `aws` | an NVMe disk of the model `Amazon EC2 NVMe Instance Storage`; on Xen also an `ephemeralN` entry in the block device mapping | the server's NVMe disks are of other models; on Xen: the mapping was read and has no such entry | anything else |
| `gcp` | a disk whose metadata `type` starts with `LOCAL` | every `type` starts with `PERSISTENT` or `HYPERDISK` | anything else |
| `azure` | a disk whose model starts with `Microsoft NVMe Direct Disk`, or a `resourceDisk/size` above 0 | no such disk, and the size is 0 | the size was not read |
| `digitalocean` | never | the server has no GPU | it has one: some have a scratch disk, and no page says that it survives a power-off |
| `hetzner`, `home` | never | always | never |

Models come from `/sys/class/nvme/*/model`. A GPU is a PCI device of class `0x03` from vendor `0x10de` or `0x1002`, or
of class `0x1200` from vendor `0x1002`, as AMD's MI300X is. An entry of AWS's mapping can be for a disk that this size
does not have, so only the older servers on Xen, where nothing says it better, go by the mapping.

### 1.3 At home

`home` is found, never asked: the host is a real computer, the card of its default route has a private IPv4 address
(RFC 1918), and the gateway is a private address in the same network. A bridge, a bond or a VLAN is followed to the card
below it (`lower_*` in `/sys/class/net`). It is not a real computer at home when one of these holds:

- `/proc/cpuinfo` has the flag `hypervisor`, or `/sys/hypervisor/type` exists;
- `sys_vendor`, `product_name`, `product_version` or `chassis_asset_tag` starts with the name of a virtual machine or of
  a cloud (`makers` in `hostfacts/home.go`, from the lists of systemd and cloud-init). An ARM server has no such flag,
  and some clouds rent out real computers;
- the driver of that card is `virtio_net`, `hv_netvsc`, `vmxnet3`, `xen_netfront` or `ena`.

A virtual machine at home is `other`: it starts on its own host. A rented real computer behind its provider's address
translation can still look like one at home. So `home` stays a guess until a laptop of the owner's is on the server's
own network for sure (`yes` in §7): before that no laptop takes it (§5.1) and nothing powers it off from inside (§6.1).

**How the server gets this yes.** Setup does it when it adds or updates the server from a laptop (D-760). The look of
install.sh says the server's own address and its gateway's card (`home_ip`, `home_gateway`, machine.md §6.2). Setup
asks the `lunafold` of this laptop, `lunafold at-home <ip/prefix> <gateway mac>`, which prints `yes`, `maybe` or `no`
by the rules of §7, changes nothing and sends nothing. Only `yes` gives install.sh `--at-home`, and the option is kept
for the updates after that (machine.md §6.9). An older `lunafold` ends with a usage error, which counts as `no`. A
server at home without this yes has no plan, `not_seen`, and stays always on; adding it again from a laptop in its own
network is the way out.

### 1.4 HostFacts

`HostFacts` = `{ "provider": HostProvider, "id"?, "region"?, "zone"?, "project"?, "account"?, "spot"?: true,
"grouped"?: true, "systemDiskLocal"?: true, "comesBack"?: true, "size"?, "localDisks": "yes"|"no"|"unknown", "model"?,
"card"?: HostCard, "at": int }`. `size` is the provider's name for the kind of server at AWS, Google Cloud and Azure,
where another size can bring local disks. `model` is the maker and the model of a `home` or `other` host. Only `home`
has a `card`. A reader takes a `provider` it does not know as `other`, and any other value of this file it does not know
as `unknown` or `failed`.

`HostCard` = `{ "name", "mac", "ip", "gatewayMac"?, "wired": bool, "wake": "on"|"off"|"no"|"unknown" }`. `ip` is IPv4
with its prefix length. `gatewayMac` comes from `/proc/net/arp`. `wired`: a physical card with no `wireless` folder.
`wake` is the card's setting for the magic packet: armed, supported but not armed, not supported, or not read.

### 1.5 Coming back by itself (`comesBack`)

After its next start Lunafold has to be on the server again by itself. Without that the server would run, and cost
money, where nothing of Lunafold's sees it or stops it. So a machine without `comesBack` has no plan (§4). It is true
when both hold:

- **Docker starts with the server.** The installer knows and says so (`--docker-at-boot`).
- **A stop does not erase the disk that holds Docker's own folder,** and with it the machine's container and its data.
  Docker mounts `/etc/hosts` into every container from that folder, so `/proc/self/mountinfo` has the number of its
  disk. A partition is followed to its disk, and a RAID or a volume to the disks below it (`slaves`).

Of such a disk the model is `Amazon EC2 NVMe Instance Storage`, `Microsoft NVMe Direct Disk...`, `EphemeralDisk`, or
`nvme_card` with or without a number (Google's Local SSD; its other disks are `nvme_card-pd` and `PersistentDisk`).
Azure's temporary disk has only its place on the bus: VMBus `00000000-0001-...`, or
`f8b3781a-1e82-4818-a1c3-63d806ec15bb` with LUN 1.

### 1.6 At each start of the runner

The facts of an installation get old: the owner gives the server another size, or makes a second server from its disk.
`hostfacts.Refresh` is for the runner, which looks again at each start from its own container and network. It can take
three times `hostFactsTimeoutMs`, so it runs beside the start and never holds it up.

- The size, the disks, `spot`, a group and an ephemeral system disk count from then on; what cannot be read stays as it
  was. AWS gives no token there, so its id, size and disks come from the host's files. The network card of a server at
  home cannot be seen from there and stays too.
- **Another provider or another id, or without a provider another model, is another server,** made from an image or a
  snapshot. It gets no facts at all: with the old ones a stop would go to the server that it was made from. The router
  gets the provider `other` with `noPlan: "ids"`, as from an older installation without `LUNAFOLD_HOST_FACTS`. AWS's
  older servers, on Xen, do not have their id in their files, so there a second server is not noticed.

## 2. What each provider does

A stop is always the provider's own clean stop. `examples/power/PowerProviders.json` is normative for the columns the
code uses (`POWER_PROVIDERS` in contracts/ts, `PowerTable` in Go). A machine connects to the router by itself, so a new
public address after a start changes nothing for Lunafold, only for the owner's own SSH.

| `provider` | Tool | A stop is | Billed while it is stopped | From inside (§6) | Start key (§8) |
|---|---|---|---|---|---|
| `aws` | `aws` | `StopInstances` | its disks and any fixed address; no computing time. Each start bills at least one minute | `never` | yes |
| `gcp` | `gcloud` | `instances.stop` | its disks and any fixed address; no CPU, memory or GPU | `checked` | no |
| `azure` | `az` | `deallocate`, never `stop`: a VM that is only stopped stays billed | its disks and network; no computing time | `never` | yes |
| `hetzner` | `hcloud` | `shutdown` | everything, until the owner deletes the server | `checked` | no |
| `digitalocean` | `doctl` | `shutdown` | everything, until the owner deletes the server | `checked` | no |
| `home` | none | the helper (§6) | there is no provider | `checked` | no |

`checked`: §6.1 decides per host. What the owner reserved at AWS, Google Cloud or Azure (capacity, a host of his own)
stays billed on top, whether a server runs in it or not.

`stopped` in the example is the one sentence the owner reads about the bill, the same in every place. Where a stop
erases disks, the owner reads one of the two sentences of `erases`, and the stop runs only after his yes (§5.3).

## 3. Results

`PowerResult` = `{ "machineId", "action": "read"|"start"|"stop", "class": PowerClass, "state": ServerState,
"message": string, "at": int }`. `PowerError` = `{ "class", "message" }`. `message` holds the provider's own words,
without secrets and at most `powerMessageMaxChars` long; it is empty for `ok` and `already`.

`ServerState`: `running`, `starting`, `stopping`, `stopped`, `stopping_billed` and `stopped_billed` (Azure: shut down,
or on the way there, but not deallocated, so still at full price), `gone`, `unknown`. After a start or a stop without
an answer (`timeout`, `unreachable`) the state is `unknown`: the order may have arrived.

| `PowerClass` | Meaning |
|---|---|
| `ok` | the provider accepted it |
| `already` | nothing to do: the server is there, or on its way there |
| `busy` | the provider is still at work on the last order; the same order works later |
| `not_signed_in` | the tool or the key has no working sign-in |
| `not_allowed` | the sign-in may not do this |
| `not_found` | the provider has no such server |
| `not_tagged` | the server does not carry this machine's tag, or it carries that of another machine (§5.1) |
| `no_capacity` | the provider has no room, or a quota is used up |
| `protected` | the owner protected the server at the provider |
| `would_erase` | the stop erases local disks, or may, and the owner did not say yes |
| `too_many_rights` | a start key that may do more than start and stop (§8.4) |
| `not_adopted` | this laptop does not run this machine's commands, or knows another plan (§5.2); nothing shows that the server is the owner's (§5.1); the start key is for another server (§8.3) |
| `no_tool` | the provider's tool is not on this laptop |
| `no_way` | the provider cannot do this with this server, or the server's group there would replace it |
| `unreachable` | no answer, or the provider's own trouble |
| `timeout` | the command ran longer than its limit, or the order came too late (§5.3) |
| `failed` | anything else; also what a reader takes for a class it does not know |

`examples/power/PowerErrors.json` is normative for the provider's words: an ordered list per provider, and the first
entry whose `match` is in the text gives the class (`classifyPower`, `ClassifyPower`; `POWER_ERRORS` holds the two
lists the router needs). The text is what the tool printed (its standard error, then its output), or the code and the
message of an error of the provider's API. Every run of white space counts as one space, because tools wrap their
lines. No match is `failed`.

## 4. The plan

`PowerPlan` = `{ "machineId", "provider", "id"?, "region"?, "zone"?, "project"?, "account"?, "size"?, "localDisks",
"card"? }`: what a laptop has to know, copied from HostFacts (`PowerPlanOf` in Go). It says which server it is and what
a stop does there, never a command, a path or a key.

| `provider` | Fields |
|---|---|
| `aws` | `id` (instance id), `region`, `account` |
| `gcp` | `id` (instance name), `zone`, `project` |
| `azure` | `id` (the VM's resource id, which names the subscription and the resource group) |
| `hetzner`, `digitalocean` | `id` (a number) |
| `home` | `card` |

There is no plan for `other`, for `grouped` and `systemDiskLocal` machines, for a machine whose ids could not be read,
for one that would start without Lunafold (no `comesBack`, §1.5), and at home for one on Wi-Fi or with `wake: "no"`,
nor for one that no laptop has seen on its own network (`not_seen`: at home, and `LUNAFOLD_HOST_POWEROFF` is `no`).
Stopping and starting such a machine stays with the owner.

### 4.1 Patterns

Every field is checked before use, by whoever uses it (`PowerPlan.Check`, `PowerField.Valid` in Go). No pattern allows
a leading `-`, a space or a quote, so a field can never become an option or a second argument.

| Field | Pattern |
|---|---|
| `id`, `aws` | `^i-([0-9a-f]{8}\|[0-9a-f]{17})$` |
| `id`, `gcp` | `^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$` |
| `id`, `azure` | `^/subscriptions/[0-9a-f-]{36}/resourceGroups/[\p{L}\p{N}_.()-]{1,90}/providers/Microsoft\.Compute/virtualMachines/[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`; the fixed words are read in either case and written like this, the subscription in lower case |
| `id`, `hetzner`, `digitalocean` | `^[0-9]{1,19}$` |
| `region` | `^[a-z]{2,4}(-[a-z]+){1,3}-[0-9]{1,2}$` |
| `zone` | `^[a-z]+-[a-z]+[0-9]+-[a-z0-9]+$` |
| `project` | `^([a-z0-9][a-z0-9.-]{0,99}:)?[a-z][-a-z0-9]{4,28}[a-z0-9]$` |
| `account` | `^[0-9]{12}$` |
| `size` | `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` |
| `card.name` | `^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$` |
| `card.mac`, `card.gatewayMac` | `^([0-9a-f]{2}:){5}[0-9a-f]{2}$` |

Azure has no resource group named `.` or `..`, which would make an address that leads elsewhere: a value with `/./` or
`/../` in it is refused.

## 5. A laptop runs the provider's own tool

The owner's own sign-in in the provider's own tool does the work. Lunafold stores no provider credential on a laptop,
and no machine ever runs a provider's tool.

A Windows PC adopts no server and runs no tool so far: its `hello` has no `power`, and `lunafold stop` and
`lunafold start` there name the app and the owner's other computers (D-762).

### 5.1 The tag

The server carries a tag at its provider: `lunafold` with the machine's device id as its value (`POWER_TAG`); at
DigitalOcean, whose tags have no value, `lunafold:<device id>`. Lunafold writes it once, when the owner adds the
machine. **Every start and stop first reads the server** and runs only when the tag is there. At home the card's MAC
address takes the tag's place.

At AWS, Google and Azure a server that is made like another one can have its tags too: AWS copies them with "launch more
like this". So there a second tag, `lunafold-server` (`POWER_SERVER_TAG`), says which server the first one is for: its
value is the first 32 characters of the plan's hash (§5.2).

The plan's id comes from the server itself, and a server that somebody took over, or that was made from an image, can
name another one of the owner's. So a laptop takes a plan (`Adopt`) only after it read the server, and changes nothing
until something shows that it is the one the owner means:

- a public address that the provider gives for it is the one at which this laptop itself reached it (§13). The address
  that it connects to the router from shows nothing: only the router says it, and a router in the wrong hands says what
  it likes. A private address shows nothing either: many networks give out the same ones;
- or the server carries this machine's tag already, from another laptop of the owner's, with the second tag for this
  very server where there is one, and this laptop keeps no other plan for the machine;
- or the owner confirms it, on this laptop, by the name that it has at the provider. Until then the answer is
  `not_adopted`, with that name in its words;
- at home the laptop is on the server's own network for sure (`yes` in §7); else `unreachable`.

A server with the tag of another machine is `not_tagged`, with that machine's id in the words, unless whoever asks says
that the other machine is gone. The owner's own command on this laptop says so when `machine.plans` no longer has that
machine; one of the proofs above is needed all the same. A sign-in that sees the server and may not tag it gives way to
another one that may. The laptop then reads the tag back, for at most `powerReadTimeoutMs`, and only then keeps the
plan.

**A machine that the owner removed is forgotten.** No command runs for it any more, no proof brings its id back, and the
laptop takes both tags off its server (§13).

### 5.2 What a laptop keeps

`~/.lunafold/state/power.json` (0600) holds, per machine, the plan, the tool's absolute path and the name of the
sign-in in that tool (an AWS profile, a gcloud configuration, an hcloud or doctl context). A laptop runs commands only
for a plan in this file, and builds each argument list itself from §5.4. An entry with `forgotten` is a machine that the
owner removed: it stays until its tags are off, and nothing else runs for it.

Whoever asks for a start or a stop names the machine and the plan's hash (`PowerPlan.Hash`): the SHA-256 of the
canonical JSON (sorted keys, no spaces, absent fields left out) of `machineId`, `provider`, `id`, `region`, `zone`,
`project`, `account` and, at home, the card's `mac`. Another hash is `not_adopted`. The size, the disks and the card's
network are not in the hash: they change while it stays the same server, and a laptop then takes the new ones over
(`Update`), never another id. So the worst that a router in the wrong hands can do is stop or start a server that this
laptop has adopted (§13), and, since the owner's yes to an erase comes through it too, erase that server's local
disks.

The sign-in is found, never asked: the tool's default first, then each name the tool lists, at most `powerSignInsMax`,
until one sees the server. What a laptop kept is looked for again, by the same rules, when the tool is in another folder
since, or when the tool's default no longer sees the server because the owner switched it; the one found is kept.

### 5.3 Rules of a run

1. The tool is a regular file in an absolute folder of `PATH`. A tool in a linked folder is never run: other machines
   write there. Neither is a link that ends in one or passes through one, nor a script whose first line names a program
   in one. Path and target are checked again at every run. The tool gets `PATH` without its relative and its linked
   folders, so what it starts does not come from there either.
2. An argument list, never a shell. Working directory `/`.
3. Standard input is `/dev/null` and the tool gets a session of its own, so it cannot ask on a terminal.
4. Its environment holds only `HOME`, `USER`, `LOGNAME`, `PATH`, `TMPDIR`, `LANG`, `LC_ALL`, the proxy variables of
   `NpmPassthrough` (`contract.NpmPassthrough`), the certificate files `AWS_CA_BUNDLE`, `REQUESTS_CA_BUNDLE` and
   `SSL_CERT_FILE`, the tools' own places (`AWS_CONFIG_FILE`, `AWS_SHARED_CREDENTIALS_FILE`, `CLOUDSDK_CONFIG`,
   `CLOUDSDK_PYTHON`, `AZURE_CONFIG_DIR`, `HCLOUD_CONFIG`), each of these files and places only outside the linked
   folders, and these fixed values: `NO_COLOR=1`, `AWS_PAGER=`, `AWS_CLI_AUTO_PROMPT=off`,
   `AWS_CLI_ERROR_FORMAT=legacy`, `CLOUDSDK_CORE_DISABLE_PROMPTS=1`, `CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=1`,
   `AZURE_CORE_ONLY_SHOW_ERRORS=true`, `AZURE_CORE_NO_COLOR=true`, `AZURE_CORE_SURVEY_MESSAGE=false`,
   `AZURE_AUTO-UPGRADE_ENABLE=false`, `AZURE_LOGGING_ENABLE_LOG_FILE=false`. While a start key is made (§8.1),
   `AWS_CLI_HISTORY_FILE=/` too: where the owner switched on the history of `aws`, it writes each answer into that file,
   and the new key is in one; it cannot open a folder as its file, says so and goes on. No Lunafold or agent credential
   is among them.
5. A read, a tag and a list end after `powerReadTimeoutMs`, a start, a stop and each command for a start key after
   `powerCommandTimeoutMs`: SIGTERM to the whole session, SIGKILL `powerKillGraceMs` later. The class is `timeout`.
6. At most `powerOutputMaxBytes` of each output are read; more is `failed`. Only `message` leaves the laptop: from the
   tool's own word for an error on (without one, its last line; at DigitalOcean the error's `detail`), white space as
   single spaces, secrets redacted (stream.md §8.7), then cut. Logs hold the action, the class, the exit status and the
   duration.
7. One command at a time per machine.
8. A start of a server that is `running` or `starting`, and a stop of one that is `stopping`, run nothing and give
   `already`; a start of one that is `stopping` or `stopping_billed` gives `busy`, and either of one that is `gone`
   gives `not_found`. A stop of one that is `stopped` gives `already`; at AWS, Google Cloud and Azure it is sent all the
   same. What they say can be some seconds old while a start that they took is on its way, and the stop of a stopped
   server changes nothing there. At Azure a VM that is only stopped, or on its way there, is deallocated.
9. **A stop asks for the owner's yes, or does not run at all,** where the server is not what it was: with `localDisks`
   other than `no`, and with a size that is not the plan's (it can have brought local disks), it gives `would_erase`
   unless the request carries that yes; in a group since (AWS's tag `aws:autoscaling:groupName`, Azure's scale set) it
   gives `no_way`.
10. **A start and a stop carry a time after which they are not run** (`notAfter`); then the class is `timeout`. The
    laptop compares it with its wall clock when the order's turn comes and again right before the command. A computer
    can fall asleep in the middle of an order; every other clock of a program stands still then, and its time limits
    with it, so the order would go out hours later. A command that runs already is not covered by this: the
    daemon ends it before the computer sleeps, and its order is `timeout` (§10.2).

### 5.4 Commands

`S` is the sign-in's option, left out for the tool's default: `--profile`, `--configuration`, `--context`.

| `provider` | Read | Start | Stop |
|---|---|---|---|
| `aws` | `aws ec2 describe-instances --instance-ids ID --region R S --output json --query Q` | `aws ec2 start-instances --instance-ids ID --region R S --output json` | `aws ec2 stop-instances --instance-ids ID --region R S --output json` |
| `gcp` | `gcloud compute instances describe ID --zone Z --project P S --format=F` | `gcloud compute instances start ID --zone Z --project P S --quiet` | `gcloud compute instances stop ID --zone Z --project P S --quiet --async`, and `--discard-local-ssd=true` with the owner's yes: Google asks for that word itself |
| `azure` | `az vm show --ids ID --show-details --output json --query Q` | `az vm start --ids ID --output none` | `az vm deallocate --ids ID --no-wait --output none` |
| `hetzner` | `hcloud server describe ID S --output json` | `hcloud server poweron ID S` | `hcloud server shutdown ID S` |
| `digitalocean` | `doctl compute droplet get ID S --output json` | `doctl compute droplet-action power-on ID S --wait --output json` | `doctl compute droplet-action shutdown ID S --output json` |

`Q` and `F` pick only the state, the size, the group, the tags and the addresses. The rest of the answer can hold
startup scripts and secrets:

```text
aws    Reservations[0].Instances[0].{state:State.Name,size:InstanceType,tags:Tags,public:PublicIpAddress,private:PrivateIpAddress}
azure  {state:powerState,size:hardwareProfile.vmSize,group:virtualMachineScaleSet.id,tags:tags,public:publicIps,private:privateIps}
gcp    json(status,machineType,labels,networkInterfaces[].networkIP,networkInterfaces[].accessConfigs[].natIP)
```

A start waits for the provider's answer, so a refusal is known at once; a stop returns early, and a later read says
when the server is off.

`M` is the machine's device id, and `H` the first 32 characters of the plan's hash.

| `provider` | Tag | Take the tag off | Sign-ins |
|---|---|---|---|
| `aws` | `aws ec2 create-tags --resources ID --tags Key=lunafold,Value=M Key=lunafold-server,Value=H --region R S` | `aws ec2 delete-tags --resources ID --tags Key=lunafold,Value=M Key=lunafold-server,Value=H --region R S` | `aws configure list-profiles` |
| `gcp` | `gcloud compute instances add-labels ID --labels=lunafold=M,lunafold-server=H --zone Z --project P S --quiet` | `gcloud compute instances remove-labels ID --labels=lunafold,lunafold-server --zone Z --project P S --quiet` | `gcloud config configurations list --format=value(name)` |
| `azure` | `az tag update --resource-id ID --operation merge --tags lunafold=M lunafold-server=H --output none` | `az tag update --resource-id ID --operation delete --tags lunafold=M lunafold-server=H --output none` | none: the id names the subscription |
| `hetzner` | `hcloud server add-label --overwrite ID lunafold=M S` | `hcloud server remove-label ID lunafold S` | `hcloud context list --output noheader --output columns=name` |
| `digitalocean` | `doctl compute droplet tag ID --tag-name lunafold:M S` | `doctl compute droplet untag ID --tag-name lunafold:M S` | `doctl auth list`, without its ` (current)` |

| `state` | AWS | Google Cloud | Azure (`VM ...`) | Hetzner | DigitalOcean |
|---|---|---|---|---|---|
| `starting` | `pending` | `PENDING`, `PROVISIONING`, `STAGING` | `starting` | `initializing`, `starting` | `new` |
| `running` | `running` | `RUNNING` | `running` | `running` | `active` |
| `stopping` | `stopping`, `shutting-down` | `PENDING_STOP`, `STOPPING` | `deallocating` | `stopping` | |
| `stopped` | `stopped` | `TERMINATED` | `deallocated` | `off` | `off` |
| `stopping_billed` | | | `stopping` | | |
| `stopped_billed` | | | `stopped` | | |
| `gone` | `terminated` | | | `deleting` | |

Any other word is `unknown`.

## 6. The helper on the host

A container cannot power its host off. Where §6.1 allows it, a small root script on the host does, when the runner
asks. It can do four things: say whether the host is busy, power the host off, restart it, and have the unit of its
graphics card look at that card (machine.md §7.9).

### 6.1 Where a power-off from inside is allowed

Only where it does what the provider's own stop does (the same bill, the same disks, the server still there) and
Lunafold can start the server again (`HostFacts.PowerOffInside` in Go). So the answer is `no` for a host without a plan
(§4), with `spot`, or with `localDisks` other than `no`. For the others:

| `provider` | Rule |
|---|---|
| `gcp`, `hetzner`, `digitalocean` | `yes` |
| `home` | `wakes:<card>`, a yes for as long as that network card is armed to wake the server (§6.3); `no` until a laptop of the owner's has seen the server on its own network (§1.3) |
| `aws` | `no`: with shutdown behavior `terminate`, which the owner can set at any time, it deletes the server, and it passes by stop protection |
| `azure` | `no`: a VM shut down from inside stays billed |

`runner facts --env` says it (`LUNAFOLD_HOST_POWEROFF`), and the installer writes it into the script. The script
decides by its own copy: no order that comes through the router or the container can change it.

A **restart** is allowed on any host with `comesBack` (§1.5), whatever the provider and with or without a plan: the
server stays the same, its disks and its bill too. The script keeps this as a word of its own.

### 6.2 The pieces

`lunafold runner helper script|path|service --name <container> [--poweroff yes|no|wakes:<card>] [--restart yes|no]`
prints each file for the installer. The name follows the installer's rule for `--name`; both options default to `no`.

| Piece | Path, owner, mode |
|---|---|
| control folder | `/var/lib/lunafold/<name>/control`, root 0700, mounted into the container at `/run/lunafold-host`. Its parent, root 0700 too, is never mounted: the script takes a request there before it reads it, and makes its answer there |
| script | `/usr/local/sbin/lunafold-host-<name>`, root 0755 |
| path unit | `/etc/systemd/system/lunafold-host-<name>.path`: `PathExists=` on the control folder's `request`, `WantedBy=paths.target` |
| service unit | `/etc/systemd/system/lunafold-host-<name>.service`: `Type=oneshot`, the script, `TimeoutSec=` as long as the runner waits, and no start limit (`StartLimitIntervalSec=0`): with systemd's own, the sixth request in ten seconds would end the path unit until the next boot |

Only the runner, which is root in the container, can enter the folder; agents run as `luna` (machine.md §1.2). The
script takes only what root wrote, so a folder that stands open by mistake lets nobody else ask.

### 6.3 A request and its answer

- The runner writes `<verb> <unix seconds> <id> <when>` to a temporary file in the folder and renames it to `request`,
  one at a time. `verb` is `check`, `poweroff`, `restart` or `gpu`, and `id` is 1 to 40 characters of `[A-Za-z0-9_-]`.
  `when` says what may keep the host on: `idle`, anything else that runs there; `any` (the owner asked), only what might
  keep it from starting again. A `check` says what a `poweroff` with the same `when` would meet.
- The script moves whatever is at the path out of the folder and then reads it: only a regular file that root owns and
  that is not a link. It ignores a line that breaks the format or comes from the future.
- It acts on a request only in the first `hostAnswerMs` less 2 s, and looks at the age again right before it powers off.
  The runner waits `hostAnswerMs` and removes its request when it gives up, or when whoever asked it does. A request
  that the script has taken by then cannot be taken back: its answer is waited for. So nothing happens any more once
  the runner has given up, and a request left behind by a power cut never powers the host off at its next start.
- It writes its one line outside the folder and renames it to `result`: `idle <id>`, `busy <id> <reasons>`,
  `refused <id>` (not allowed on this host), `asked <id>`, or `off <id>`, and then it powers off with `systemctl
  poweroff`. An answer that cannot be left there powers nothing off. The runner takes only the answer to its own id.
- `restart` answers `restarting <id>` in place of `off <id>`, and then runs `systemctl reboot`. Everything else is as
  for `poweroff`, but `wake_off` holds no restart back: no packet has to start the server.
- `poweroff ... idle` on a busy host answers `busy` and powers nothing off. `poweroff ... any` looks only at
  `shutdown_lock` and `wake_off`, and at its own age.
- **Before every `restart` of a server with a graphics card its unit looks last** (machine.md §7.10): the script runs
  `gpu-unit.sh restarts --name <name> <when> [<reason>...]`, with the reasons it found itself. With `any` the unit holds
  a restart back only where the kernel that starts next is not whole: `busy` with `next_kernel`. With `idle` nobody
  tapped this restart, and the unit says whether anybody uses the server, in place of the checks below for `idle`: its
  no is `busy` with `check_failed`. Where the restart does not come after that yes, the unit hears `late`.
- `gpu` starts the unit of the graphics card (machine.md §7.11) and answers `asked`, or `refused` where there is none.
  Its `when` says nothing. No host forbids it: it restarts nothing by itself.

| Reason | When |
|---|---|
| `login_session` | a login, or a program that one left running: every session of logind but a display manager's and the manager of a user's services |
| `other_container` | a running container that is not this machine's |
| `virtual_machine` | a running virtual machine of QEMU (libvirt, Proxmox), VirtualBox or VMware |
| `cpu_load` | a 1 or 15 minute load average of `hostBusyLoadHundredths` / 100 or more, whatever the number of CPUs |
| `gpu_use` | a GPU busier than `hostBusyGpuPercent`: `nvidia-smi`, or an AMD card's `gpu_busy_percent`; an AMD card that sleeps is not busy |
| `check_failed` | a check failed, printed no number or took too long, so the host counts as busy |
| `shutdown_lock` | a program holds systemd's shutdown lock, as apt does while it installs: a host cut off there may not start again |
| `next_kernel` | a `restart ... any` where the graphics driver is not whole for the kernel that starts next |
| `wake_off` | under `wakes:<card>`, the card is not armed: `ethtool` has no `g` in `Wake-on`, or without `ethtool` the kernel's `device/power/wakeup` is not `enabled`. The setting can go back at a boot, and then no packet would start the server |

### 6.4 The host piece `10-power.sh`

The helper gets onto the host with the piece `deploy/host/10-power.sh` (machine.md §6.9), which root runs at each
install and update:

- `before`: `docker.service` and `containerd.service` are enabled when they are disabled, so that Docker starts with the
  server (§1.5); one that the owner masked stays so. Then `runner facts --env` out of the new image (§1); the three
  files of §6.2 for this host, each written beside its place and renamed; `systemctl daemon-reload` and `enable --now`
  of the path unit. It prints the volume of the control folder and three lines: `env LUNAFOLD_HOST_FACTS=<value>`,
  `env LUNAFOLD_HOST_POWEROFF=<value>` and, on a host with `comesBack`, `env LUNAFOLD_HOST_RESTART=yes`. Without
  systemd, or when a file or a unit could not be put there, it takes back what it did and prints
  `env LUNAFOLD_HOST_FACTS=<value>` and `env LUNAFOLD_HOST_POWEROFF=no`: the server then has its plan and no helper.
- At home, and only with the option `--at-home`, it arms the network card for the magic packet, now with `ethtool` and
  for each later boot with a `.link` file for systemd-udevd, `/etc/systemd/network/00-lunafold-<name>.link`. A card gets
  only one such file. So the piece takes over the settings of the one that applies to the card now
  (`udevadm test-builtin net_setup_link`), puts the card's MAC address in the place of its match, with `Type=ether`,
  which leaves out a VLAN or a bridge with the same address, and adds `WakeOnLan=magic`: without the old `NamePolicy=`
  the card would have another name after the next boot and the server no network. The piece leaves no file, and the card
  is armed until the next boot only, when it cannot read the old one, when settings of that one stand in a folder beside
  it (`.link.d`) or hold a password, and when `udevadm` says afterwards that the new file does not apply or gives the
  card another name. `ethtool` comes after `udevadm`, which can set the card by the old file once more, and the facts
  are read again after both, so that `wake` is what holds now. A card that cannot wake the server is told to the owner,
  once.
- `remove`: the units off and gone, the script, the `.link` file and the control folder. It leaves the host's own
  setting of the card as it is. Docker goes on starting with the server, since something else of the owner's may count
  on that by now; the piece says so when it had switched that on.

Run again it gives the same result, and a piece that was cut off in the middle is put right by the next run.

## 7. Wake-on-LAN

A `home` machine is started with the magic packet: 6 bytes `FF`, then the card's MAC address 16 times (102 bytes), over
UDP to port 9 of the subnet's broadcast address and of `255.255.255.255`, `wakePackets` times, `wakePacketGapMs` apart,
from the interface on that subnet.

- **Only from the same network.** A laptop is there (`yes`) when the MAC address of its own gateway is the card's
  `gatewayMac`; it may be there (`maybe`) when only the subnet fits, or when one of the two gateway addresses is not
  known; else `no`. `yes` and `maybe` send: a packet on a wrong network wakes nothing. `no` sends nothing and gives
  `unreachable`. An address that several routers share is the same in networks everywhere and never gives a `yes`:
  VRRP's `00:00:5e:00:01` and `00:00:5e:00:02`, HSRP's `00:00:0c:07:ac` and `00:00:0c:9f:f*`.
- **No packet after the order's time** (`notAfter`, §5.3): then the class is `timeout`.
- **macOS asks once** for the Local Network permission before a launchd agent may broadcast. Without it a program may
  also see an empty neighbour table (seen on macOS 27.0.1), so `maybe` is common before the first yes.
- **Only a Mac sends it** so far. Elsewhere the answer is `no_way`.
- A sent packet is `ok` and proves nothing. The machine's `hello` does. A machine counts as startable only after one
  real stop and wake, because the BIOS setting cannot be read.
- A `home` machine has no stop command on a laptop (`no_way`): the helper stops it.

## 8. The start key

With every laptop off, the router can start a server with a key that can start it, stop it and nothing else. AWS and
Azure can limit a key like that to one server. Google Cloud can too, and has none yet. A Hetzner or DigitalOcean token
reaches every server of a project or an account and can do more than start and stop, so there is never a start key
there.

### 8.1 Its rights, and how it is made

A laptop makes the key with the provider's own tool and the owner's own sign-in (§5.3), after the owner's yes (§8.6),
and sends it to the router (§8.5). It keeps no copy, and the secret is never an argument, in a log or in a
file.

**AWS:** an IAM user `lunafold-<device id>` with one access key and this one inline policy, `lunafold-start-stop`:

```json
{ "Version": "2012-10-17", "Statement": [
  { "Effect": "Allow", "Action": ["ec2:StartInstances", "ec2:StopInstances"],
    "Resource": "arn:aws:ec2:<region>:<account>:instance/<id>",
    "Condition": { "StringEquals": { "aws:ResourceTag/lunafold": "<device id>" },
      "Null": { "aws:TokenIssueTime": "true" } } },
  { "Effect": "Deny", "NotAction": ["ec2:StartInstances", "ec2:StopInstances"], "Resource": "*",
    "Condition": { "BoolIfExists": { "aws:ViaAWSService": "false" } } } ] }
```

- `Null`: only temporary credentials carry `aws:TokenIssueTime`. Anybody with the key can ask for some
  (`sts:GetSessionToken` needs no right), and they would go on for up to 36 hours after the key is deleted.
- The `Deny` wins over every other policy: what the account opens to all its users stays closed to this one. It leaves
  out what EC2 asks for in the user's name (`aws:ViaAWSService`), as for the key of an encrypted disk.
- There is no right to read: `ec2:DescribeInstances` cannot be limited to one server. So the router learns the state at
  AWS only from the answers to a start and a stop.

**Azure:** a custom role `lunafold-<device id>` with five actions, and an app `lunafold-<device id>-<ULID>` that has it
at the VM's own scope, with one client secret. The secret is valid for `startKeyAzureYears`, and `endsAt` is one day
earlier. The actions:

- `Microsoft.Compute/virtualMachines/instanceView/read` and `Microsoft.Resources/tags/read`: the state and the tag. Not
  the VM's own `read`, which gives its start script (`userData`) too;
- `Microsoft.Compute/virtualMachines/start/action` and `Microsoft.Compute/virtualMachines/deallocate/action`;
- `Microsoft.Authorization/permissions/read`: the key's own rights.

Each key at Azure is an app of its own, with a name that nobody can guess: `az` takes an app that has the name already
as it is, whoever made it, and deletes its secrets.

**A new key takes the place of the old one only when the router has it.** Only then is the old one deleted at the
provider. When a step fails, the router's answer among them, what this run made is removed again and the old key goes
on working. What could not be deleted is deleted by the next run. A key that another laptop makes at the same time is
left alone, with all that it needs.

No key is made for an AWS server with a disk that is encrypted under the owner's own KMS key, since a start then needs
rights on that key, nor outside AWS's standard regions. Then, and where the owner's sign-in may not make keys, the
machine has no start key and everything else works.

### 8.2 Where it is kept

Sealed in the router, and nowhere else. The secret is encrypted with AES-256-GCM. The key for it comes from the Worker
secret `LUNAFOLD_START_KEY_SECRET` (config.md §4) by HKDF-SHA-256 with the info `lunafold start key v1`; the nonce is 12
random bytes; the additional data is the canonical JSON of the device id and every other field, so sealed bytes work
for no other machine, server or key id. No route returns it, no log or error text holds it. Setup makes the Worker
secret once, with the first deploy that finds none, and never makes another: a new one makes every kept key useless.
Without it
the router refuses a key with `409 start_key_unavailable`.

The router forgets a key with `DELETE` (§8.5), with the machine's device, when the machine is enrolled again (it can be
another server then), and at a recovery (auth.md §6), since whoever had the router may have had its keys. That deletes
the router's copy only. The router then keeps a mark with the machine's id and the plan's hash, and a laptop with the
owner's sign-in deletes the key at the provider (`startkey.Remove`, §8.6).

### 8.3 What the router calls

Every call has a limit of `startKeyCallTimeoutMs` (at Azure one limit for all calls of a check or a run), follows no
redirect and has no retry inside. At most `powerOutputMaxBytes` of an answer are read; a longer one counts as no answer.
An answer 429 or 5xx that no word of §3 fits is `unreachable`, not `failed`.

- **AWS:** `POST https://ec2.<region>.amazonaws.com/` with a form body, signed with Signature Version 4 for the service
  `ec2`: `Action=<action>&Version=2016-11-15&InstanceId.1=<id>`, and `&DryRun=true` for a check. The answer is XML: an
  error's `<Code>` and `<Message>` are the text of §3, and `currentState` gives the state.
- **Azure:** a token from `POST https://login.microsoftonline.com/<tenant>/oauth2/v2.0/token` (client credentials, scope
  `https://management.azure.com/.default`). Then, below `https://management.azure.com<id>`: `GET /instanceView`,
  `POST /start` and `POST /deallocate` with `api-version=2026-04-01`; `GET
  /providers/Microsoft.Resources/tags/default?api-version=2021-04-01`; and `GET
  /providers/Microsoft.Authorization/permissions?api-version=2022-04-01`, also below the VM's resource group. The text
  of §3 is `error.code` and `error.message`, or the token answer's `error` and `error_description`.
- **An order names the server** by the plan that its machine reports now. A key for another one does nothing
  (`not_adopted`), and a stop with `localDisks` other than `no` needs the owner's yes (`would_erase`).
- A start or a stop gives a PowerResult, `already` when the server was there before. At Azure the router first reads the
  VM and goes on only when the tag is there; at AWS the policy does that. `read` gives the state at Azure and `no_way`
  at AWS.
- **A stop at Azure always ends in `deallocated`.** Nothing is sent only to a VM that is `deallocating`. One that is
  stopped, or stopping, stays billed and is deallocated; one that is `deallocated` gets the deallocate all the same and
  gives `already`, since what Azure says can be older than a start that it just took.
- **One order at a time for a machine.** While a start or a stop is on its way, the same order gets its answer and the
  other one gets `busy`. The same order again within `startKeyRetryMs` after the provider took it sends nothing and gets
  that answer again, so two taps start a server once.

### 8.4 Checks

A check runs when a key is added, then every `startKeyCheckMs`, and at once when the provider answers a start or a stop
with `not_signed_in` or `not_allowed`: the owner is offered a new key today, not tomorrow (§8.6). It passes only when
the key can do both things and, as far as the provider tells, no more:

- **AWS:** six dry runs. `StartInstances` and `StopInstances` answer `DryRunOperation`. `TerminateInstances` and
  `DescribeInstances`, which nearly every wider key may do, answer `UnauthorizedOperation`; what AWS says only to a key
  that may do it (`DryRunOperation`, or a word of the classes `protected`, `busy` and `no_way`) is a right too many. And
  a start and a terminate of `i-00000000000000000`, which no server has: when the terminate is `UnauthorizedOperation`
  and the start `InvalidInstanceID`, or when the start is `DryRunOperation`, the key may start other servers too.
- **Azure:** the VM is there with the tag; the actions that `permissions` lists at the VM are the five of §8.1 and no
  other; and at the VM's resource group the key has none, or may not even ask.

**What stays unseen.** No page says whether EC2 looks at the right or at the id first. If at the id, both answers for
the server that does not exist are the same, and a right to start other servers shows nowhere. A right outside EC2, or
outside the VM's resource group, shows nowhere either. The keys that §8.1 makes have none of these.

A key that may do more is refused with `422 start_key_refused` (`too_many_rights`), and so is one whose server is not
there (`not_found`), because then nothing shows what it may do. The router forgets the sealed bytes at once when a later
check finds a right too many, and after a second look when it finds no server.

A new key takes effect at the provider only after a while (Azure: up to 10 minutes). Until `startKeySettleMs` after it
was added, a failed check leaves it as it is and runs again every `startKeyRetryMs`. After that, a check that fails
twice, `startKeyRetryMs` apart, makes it `failed` and raises the warning `start_key_failed`; one that passes makes it
`ready` and clears the warning. The warning names the machine and the class, not the provider's words, because the
machine reads warnings too. A check that is `unreachable` changes nothing; the next one runs as usual, after
`startKeyRetryMs` for a key that is `checking` or failed once, else after `startKeyCheckMs`. A `failed` key is still
checked every day.

### 8.5 Routes

| Route | Auth | Request | Response |
|---|---|---|---|
| `PUT /v1/devices/{id}/start-key` | admin; a laptop with a permit (§8.6) | `StartKeyRequest` | `200 StartKeyStatus` after the first check: `ready` or `checking`; `422 start_key_refused` (`details`: PowerError), and nothing is stored; `422 invalid_request` for a field that breaks its pattern; `409 start_key_unavailable`; `403 forbidden`: a laptop without a permit for exactly this; `404 not_found`: no such machine device |
| `GET /v1/devices/{id}/start-key` | owner, laptop | | `200 StartKeyStatus` (`state: "none"` without a key) |
| `DELETE /v1/devices/{id}/start-key` | owner (web: step-up) | | `204`, also without a key; `403 step_up_required`. Without the key a server that is off stays off until a laptop is on |

- The first check waits for the provider, and what the owner does meanwhile counts. The router stores nothing and
  answers `404 not_found` when the machine went, `401 unauthorized` when the caller's token was revoked (its laptop
  removed, a recovery), and `409 invalid_state` with `state: "start_key_changed"` when the key was removed or a newer
  one sent.
- `StartKeyRequest` = `{ "provider": "aws"|"azure", "id", "region"?, "account"?, "tenant"?, "keyId", "secret",
  "endsAt"?, "orderId"? }`. `id` as in the plan. AWS: `region`, `account`, and the access key id and secret access key;
  `region` is one of the standard regions, `^(af|ap|ca|eu|il|me|mx|sa|us)-[a-z]+-[0-9]{1,2}$`. Azure: `tenant` and
  `endsAt`, and the client id and client secret. `orderId` names the permit; an admin's token needs none.
- `StartKeyStatus` = `{ "state": "none"|"checking"|"ready"|"failed", "provider"?, "id"?, "addedAt"?, "checkedAt"?,
  "endsAt"?, "error"?: PowerError, "orderId"? }`, never the key or its id. `error` is the last failed check. `orderId`
  is that of the request that brought the key. A laptop whose `PUT` got no answer reads it: with its own `orderId` there
  the router has the key, and the laptop keeps it at the provider; with another one, or none, it takes its key away
  again. It asks every `startKeyRetryMs` for up to `powerCommandTimeoutMs`, since the router may still check the key.
  When the router says nothing in all that time, or the computer goes to sleep, nobody knows, and the laptop deletes
  neither the new key nor the old one: the router has one of them, nobody holds the other's secret, and the next key
  takes both places.
- Adding and removing a key raise `security_event` (`start_key_added`, `start_key_removed`, with `deviceId`).

### 8.6 The owner's yes

The card of a server offers the key ("Start it with your computers off, too") when the server has a plan at AWS or
Azure, the router has its secret and no working key, and a laptop that has adopted the server is awake. One yes is
enough: on the card, with an unlock, or in the terminal, where the command that adds a server asks for it.

`POST /v1/machines/{id}/start-key` `{}` (web: step-up; an admin's token) → `202`. The router then picks one laptop, the
one that asked or the first awake one that has adopted the plan, and stores a **permit** before it sends `machine.key`
with `make`: this laptop, this machine, this plan's hash, this order id, until `startKeyTapMs` from now. The laptop
makes the key (§8.1) and puts it with its own device token and the order id.

- A `PUT` with a laptop's token passes only with a permit that fits in all four, and whose plan names the server that
  the request names. The `PUT` that stores a key uses the permit up; a refused key leaves it for the time that is left.
  A machine's token never passes.
- `409 start_key_unavailable`: no Worker secret, or no key exists for this provider. `409 invalid_state` with
  `state: "no_laptop"`: no laptop that has adopted the server is awake. A second yes while a permit stands gives `202`
  and changes nothing.
- `machine.key_result` ends the order. `ok` says that the router has the key and that no older one is left at the
  provider. Another class without a stored key is the card's `keyError`, and the card offers the key again. After a
  stored key it says that an older one can still be there: the new key works, and the mark of §8.2 stands beside it. The
  same holds for a permit that ran out without an answer (`timeout`).
- A laptop whose daemon ended in the middle of the order answers `timeout`. The router knows by the used permit whether
  it has the key.
- A yes while a laptop still deletes a key goes to that laptop, which does one after the other.

**Renewal.** From `startKeyRenewMs` before `endsAt` on, and while a mark stands beside a working key, the router gives
the permit itself, to an awake laptop that has adopted the server, at most once a day. The first yes covers it: the new
key has the same rights on the same server. One that fails is no `keyError`: the key that works goes on.

**A key that the router forgot** leaves the mark of §8.2. The next awake laptop that has adopted the server gets
`machine.key` with `remove` and deletes the key at the provider. `ok` and `not_found` take the mark away, and so does
the `ok` of a new key, since making one deletes the old ones itself; an admin's `PUT`, after which nobody says more,
takes it away at once. No `remove` is sent while the router has a key or a permit for the machine: it would delete the
new one. A machine that the owner removed keeps its mark, and the laptop its plan, until the key is gone; only then the
router names it in `removed` (§10.1).

## 9. Sources

Read on 2026-12-21 and 22.

- **AWS:** [StartInstances](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_StartInstances.html),
  [StopInstances](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_StopInstances.html),
  [error codes](https://docs.aws.amazon.com/ec2/latest/devguide/errors-overview.html),
  [actions and conditions](https://docs.aws.amazon.com/service-authorization/latest/reference/list_ec2.html),
  [stop and start](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/how-ec2-instance-stop-start-works.html),
  [instance store](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instance-store-lifetime.html) and
  [how it is attached](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/add-instance-store-volumes.html),
  [shutdown behavior](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/Using_ChangingInstanceInitiatedShutdownBehavior.html),
  [stop protection](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-stop-protection.html),
  [Auto Scaling](https://docs.aws.amazon.com/autoscaling/ec2/userguide/ec2-auto-scaling-health-checks.html),
  [disk encryption](https://docs.aws.amazon.com/ebs/latest/userguide/ebs-encryption-requirements.html),
  [metadata](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-instance-metadata.html),
  [a server's own files](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/identify_ec2_instances.html),
  [the tag of a group](https://docs.aws.amazon.com/autoscaling/ec2/userguide/ec2-auto-scaling-tagging.html),
  [answers that are not up to date](https://docs.aws.amazon.com/ec2/latest/devguide/eventual-consistency.html),
  [reserved capacity](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/capacity-reservations-pricing-billing.html),
  [temporary credentials](https://docs.aws.amazon.com/STS/latest/APIReference/API_GetSessionToken.html) and
  [who may ask for them](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_temp_control-access_getsessiontoken.html),
  [condition keys](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_condition-keys.html),
  [Deny and Allow](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_evaluation-logic_policy-eval-basics.html),
  [errors of the tool](https://docs.aws.amazon.com/cli/latest/userguide/cli-usage-error-format.html),
  [its history](https://github.com/aws/aws-cli/tree/v2/awscli/customizations/history).
- **Google Cloud:** [stop and start](https://docs.cloud.google.com/compute/docs/instances/stop-start-instance),
  [states and billing](https://docs.cloud.google.com/compute/docs/instances/instance-lifecycle),
  [Local SSD](https://docs.cloud.google.com/compute/docs/disks/local-ssd),
  [managed instance groups](https://docs.cloud.google.com/compute/docs/instance-groups/about-repair),
  [metadata](https://docs.cloud.google.com/compute/docs/metadata/predefined-metadata-keys),
  [the names of its disks](https://github.com/GoogleCloudPlatform/guest-configs),
  [reserved capacity](https://docs.cloud.google.com/compute/docs/instances/reservations-overview),
  [the tool](https://docs.cloud.google.com/sdk/gcloud/reference/compute/instances/stop).
- **Azure:** [states and billing](https://learn.microsoft.com/en-us/azure/virtual-machines/states-billing),
  [reserved capacity](https://learn.microsoft.com/en-us/azure/virtual-machines/capacity-reservation-overview),
  [ephemeral OS disks](https://learn.microsoft.com/en-us/azure/virtual-machines/ephemeral-os-disks),
  [the temporary disk's place](https://github.com/Azure/WALinuxAgent/blob/master/config/66-azure-storage.rules),
  [repairs in a scale set](https://learn.microsoft.com/en-us/azure/virtual-machine-scale-sets/virtual-machine-scale-sets-automatic-instance-repairs),
  [metadata](https://learn.microsoft.com/en-us/azure/virtual-machines/instance-metadata-service),
  [user data](https://learn.microsoft.com/en-us/azure/virtual-machines/user-data),
  [Instance View](https://learn.microsoft.com/en-us/rest/api/compute/virtual-machines/instance-view),
  [tags](https://learn.microsoft.com/en-us/rest/api/resources/tags/get-at-scope),
  [Start](https://learn.microsoft.com/en-us/rest/api/compute/virtual-machines/start),
  [Deallocate](https://learn.microsoft.com/en-us/rest/api/compute/virtual-machines/deallocate),
  the caller's rights [at a VM](https://learn.microsoft.com/en-us/rest/api/authorization/permissions/list-for-resource)
  and [at a group](https://learn.microsoft.com/en-us/rest/api/authorization/permissions/list-for-resource-group),
  [custom roles](https://learn.microsoft.com/en-us/azure/role-based-access-control/custom-roles),
  [how long a role takes](https://learn.microsoft.com/en-us/azure/role-based-access-control/troubleshooting),
  [service principals](https://learn.microsoft.com/en-us/cli/azure/ad/sp) and
  [how the tool makes one](https://github.com/Azure/azure-cli/blob/dev/src/azure-cli/azure/cli/command_modules/role/custom.py),
  [the tool's messages](https://github.com/Azure/azure-cli/blob/dev/src/azure-cli-core/azure/cli/core/_profile.py),
  [its own upgrade](https://github.com/Azure/azure-cli/blob/dev/src/azure-cli/azure/cli/__main__.py).
- **Hetzner:** [billing](https://docs.hetzner.com/cloud/billing/faq/),
  [tokens](https://docs.hetzner.com/cloud/api/getting-started/generating-api-token/),
  [API and metadata](https://docs.hetzner.cloud/),
  [the tool](https://github.com/hetznercloud/cli/tree/main/docs/reference/manual),
  [error codes](https://github.com/hetznercloud/hcloud-go/blob/main/hcloud/error.go).
- **DigitalOcean:** [billing](https://docs.digitalocean.com/products/droplets/details/pricing/),
  [shutdown](https://docs.digitalocean.com/reference/doctl/reference/compute/droplet-action/shutdown/),
  [the scratch disk](https://docs.digitalocean.com/products/droplets/how-to/gpu/use-scratch-disk/),
  [token scopes](https://docs.digitalocean.com/reference/api/scopes/).
- **Hosts:** [cloud-init's provider rules](https://github.com/canonical/cloud-init/blob/main/tools/ds-identify),
  [systemd's names of virtual machines](https://github.com/systemd/systemd/blob/main/src/basic/virt.c),
  [Docker at boot](https://docs.docker.com/engine/install/linux-postinstall/),
  [Wake-on-LAN](https://en.wikipedia.org/wiki/Wake-on-LAN) and [its setting after a boot](https://wiki.debian.org/WakeOnLan),
  shared router addresses: [VRRP](https://www.rfc-editor.org/rfc/rfc9568), [HSRP](https://www.rfc-editor.org/rfc/rfc2281),
  [systemd.path](https://www.freedesktop.org/software/systemd/man/latest/systemd.path.html),
  [start limits](https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html),
  [systemd's shutdown lock](https://systemd.io/INHIBITOR_LOCKS/) and
  [who it stops, by version](https://github.com/systemd/systemd/blob/main/NEWS),
  [an AMD card's use](https://github.com/torvalds/linux/blob/master/drivers/gpu/drm/amd/pm/amdgpu_pm.c),
  [a clock that stands still in a sleep](https://pkg.go.dev/time#hdr-Monotonic_Clocks),
  [Local Network permission](https://developer.apple.com/documentation/technotes/tn3179-understanding-local-network-privacy).

## 10. Orders

The router decides what happens to a server and in which order. It knows no address and no command: it names a machine
and a plan's hash, and whoever gets the order builds the command (§5.2). Everything here is one step of one of the two
sequences of §11 and §12. **Nothing in Lunafold starts or stops a server by itself:** each sequence begins with the
owner's Start, Stop or Restart, on a page or in a terminal. One restart begins without a tap: the one that a new
graphics driver needs on a server that is new, which the owner agreed to when he added it (§12.3). When he picks a
server that is off for a session, that is his Start too (D-759, modes.md §8.1). A message to a session of a stopped
server waits; it starts the server only with the button that says so.

### 10.1 What each side reports

| Who | Where | What |
|---|---|---|
| server | `device.status`, `power`: PowerReport | the provider; its plan with the hash, or why it has none (§4); whether the helper may power off and restart this host (§6.1); programs that run (§11.5) |
| laptop | `device.status`, `powers`: PowerAdopted[] | which plans it has adopted |
| router | `machine.plans` to each laptop: `servers`: PowerServer[], `removed`?: device ids | the servers with a plan, all of them each time; and the machines in this laptop's `powers` that the owner removed, once no key of theirs is left (§8.6) |

`machine.plans` goes out after a laptop's `hello`, when a server with a plan changes, when the owner removes a machine,
and after `machine.key_result`.

The router keeps the last report of a server: a server that is off cannot say what it is. A report with another hash
replaces it. So a laptop that adopted the old plan counts no more, a start key for the other server does nothing
(§8.3), and the server is not stopped with an old yes.

### 10.2 An order for a laptop

`machine.power` carries a PowerOrder: `{ "orderId", "machineId", "action": "read"|"start"|"stop", "planHash",
"eraseOK"?, "notAfter" }`. `machine.power_result` answers it: `{ "orderId", "result": PowerResult }`.

- **An order id runs once.** It is `pwr_` and a ULID. The laptop writes the id into
  `~/.lunafold/state/power-orders.json` (0600) before it begins and the result when it has one, and keeps both for
  `powerOrderKeptMs`. The same id again gets the same result, and `timeout` when the laptop's daemon ended in between:
  nobody knows then what the provider did, and the router reads (§12.2).
- **An order without an answer goes out again,** with the same id, at each `hello` of its laptop and when the router
  starts anew: the order or its answer may have gone into a line that was dead. `machine.key` does the same.
- **`notAfter` is by the router's clock,** `powerOrderTtlMs` after the order was written. The laptop knows that clock
  from `welcome.serverTime`, against its own wall clock as it was before its `hello` left. It never takes the time from
  the order's own envelope: a message can lie in a socket while the computer sleeps. After `notAfter` nothing begins,
  and the answer is `timeout`.
- The laptop checks the plan's hash against its own file, and never takes a plan from an order. Rules 7 to 10 of §5.3
  hold for each order.
- Before the computer sleeps, the daemon ends a command that runs. It answers `timeout`, or says so after it woke. For
  `sleepFlushBudgetMs` after that no order begins: it is `timeout` too. Nobody says when a sleep was called off, so the
  time ends it.
- An order without an answer counts as `timeout` once `notAfter`, `powerCommandTimeoutMs` and `powerReadTimeoutMs` have
  passed.

### 10.3 An order for the server

`device.poweroff` carries an OffOrder: `{ "orderId", "step": "save"|"off"|"restart"|"back", "leftOK"?, "endPrograms"?,
"idle"?, "notAfter"? }`. `device.poweroff_state` answers it with an OffState: `{ "orderId", "step", "state", "left"?,
"programs"?, "reasons"? }`. All steps of one stop carry the same order id.

| Step | What the server does | `state` |
|---|---|---|
| `save` | looks for programs (§11.5), then ends its sessions and the installs of projects (environment.md §10.2), for at most `revokeDeadlineMs`, then saves everything (§11.3) | `busy` with `programs`: they run, nobody agreed to end them, and nothing was ended; `saving` with what is left, from the end of its sessions on, which send their files too, at most every `powerProgressMinMs` and at least every `powerSaveStallMs`; then `saved`, with the programs that run by then, or `stalled` |
| `off` | asks the helper for `poweroff ... any` (§6.3) | `off`, `busy`, `no_helper`, `refused`, `late`, or `not_saved` |
| `restart` | asks the helper for `restart ... any`, or for `restart ... idle` when the order says `idle`: nobody tapped it (§12.3) | `restarting`, and the others of `off` |
| `back` | stops saving and takes work again; for an older order than its last one it does nothing | none |

- A step again with the same order id does nothing twice: the server says again how far it is. A `save` with another
  `leftOK` or `endPrograms` begins anew.
- **`off` and `restart` run only when this process of the runner said `saved` for the same order,** at most
  `powerSaveStallMs` ago. Else the answer is `not_saved` and the router saves again. So nothing powers a server off
  after a runner that started anew in between, after `back`, or after a time in which a program can have written more.
- `refused` is never a guess: a runner that just started waits until it knows what its host allows, or until `notAfter`.
- `busy` with `shutdown_lock` alone is no end, and the server does not tell it: it asks the helper again every
  `powerLockRetryMs` until `notAfter`, then it says `late`. Any other `busy`, `no_helper` and `refused` are the end of
  this way.

## 11. A stop

### 11.1 The states

The router keeps one record for each server, and stores each change before the message that follows from it leaves. A
router that starts anew goes on from the record: what it had sent goes out again with the same order id. The record
moves only by the events of this table. An event that changes nothing in it stores nothing. How much is `left` while the
server saves is no step of the record: a page sees every word of it, and it is stored at most once in
`powerSaveStallMs`, so a long upload costs the owner's hub no row for each report (D-761).

| State | Event | Then |
|---|---|---|
| `on`, `not_stopped`, with the server connected | Stop | `stopping`, step `reply`. No session gets a lease for this server from here on |
| `not_started`, `not_stopped`, without a connection | Stop, when the server ran nothing of the owner's since it was off (§12.2) | `stopping`, step `going_off` by a laptop or the key; `off` at once when surely nothing started it |
| `stopping`, `reply` | no reply runs any more, or the owner said now | `device.poweroff` `save`; step `saving` |
| `stopping`, `saving` | `busy` with programs | `not_stopped`, which names them until the server's next report (§11.5); `save` again when the owner agreed to their end since that order left |
| `stopping`, `saving` | `saved` | with programs that the owner did not agree to end: `not_stopped`, which names them. Else step `going_off` by the first way (§11.2) |
| `stopping`, `saving` | `stalled` | `not_stopped`, with the files that are left (§11.3) |
| `stopping`, `reply` or `saving` | Start | `on` |
| `stopping`, `reply` or `saving` | no connection, or no word while it saves, for `powerOffWaitMs` | `not_stopped`, `unreachable` |
| `stopping`, `reply` or `saving` | `hello` | the same step goes out again |
| `stopping`, `going_off` | `not_saved` | step `saving` again, until `powerOffWaitMs` after the first `going_off`; then `not_stopped`, `timeout` |
| `stopping`, `going_off` | this way surely failed | the next way; without one `not_stopped` with its class |
| `stopping`, `going_off` | a provider's `busy`, and no other way is left | the same way again after `powerReadEveryMs`: the provider did nothing yet |
| `stopping`, `going_off` | it is off (§11.4) | `off` |
| `stopping`, `going_off` | not off after `powerOffWaitMs`, and no order that can still arrive | `not_stopped`, `timeout` |
| `stopping`, `going_off` | Start | kept as `next`; a Stop takes it back. It begins when the server is `off`, and falls away with `not_stopped` |
| `not_stopped`, `timeout` | the late `off`, `ok` or `already` of this stop | `stopping`, step `going_off` again: it goes off after all |
| `off`, without a word of a laptop, the key or a read | a read that says that it runs (§11.4) | `not_stopped`, `timeout`: its shutdown hangs, or only its connection was gone |
| `stopping` in `going_off`, `off`, `not_stopped` | `hello` with another boot id | `on`: somebody started it |
| `off` | `hello` with the same boot id | `not_stopped`, `failed`: it did not go off |
| `not_stopped`, `failed`, after such a `hello` | its connection closes within `powerOffWaitMs` | `off`: that was the last word of a system that went down. The state is read later (§11.4) |
| any | the owner removes the server, enrolls it again, or recovers the account (auth.md §6) | the record is deleted, and nothing more is sent for it. An order that already left can still happen |

- **A running reply is waited for as long as it takes.** One that waits for the owner's answer runs too, and the card
  names its session. A message that only waits for its project does not run (modes.md §8.1). Now (`now`) cuts the
  replies: `save` goes out at once, the server ends its sessions within `revokeDeadlineMs`, and everything is saved all
  the same.
- Stop again while it stops changes nothing but what the owner agrees to: `now`, `eraseOK`, `endPrograms` and `loseLeft`
  add up. A Start that takes a Stop back takes back what he agreed to with it.
- Every way to `on` or `not_stopped` sends `back`, and so does each `hello` of a server in one of these two: the one
  before can have gone into a line that was dead. The server takes work again, and its sessions go on.
- A server that is not connected cannot save, so it is not stopped: `409 invalid_state`. The exception is the second row
  of the table. For `wsCloseGraceMs` after its connection closed, a server that works still counts as connected here and
  in `can`, as its presence does (stream.md §3), and the stop waits for its `hello`.
- `hello.bootId` is the kernel's boot id. A runner that starts anew says the same one; a host that was off says another.
  From a server that sends none, `hello` after `off` counts as another boot.

### 11.2 The ways

A stop tries these in their order, each once, and only the ones there are:

1. **helper**: the server's own, where `power.off` says so (§6.1);
2. **computer**: an awake laptop that has adopted the plan; not at home, where a packet can only start a server;
3. **key**: the start key.

- A stop that a laptop asked for with its own token goes only to the helper and to that laptop. Once the owner asks for
  the same on a page, every way counts. What a laptop agrees to joins the stop that he asked for on a page: it adopted
  the server with his sign-in at the provider, and could stop it without the router.
- With `localDisks` other than `no` the owner agrees to the erase first (`eraseOK`); else `409 would_erase`, and nothing
  begins. The order for the laptop or the key carries that yes.
- After a `timeout` too the next way is tried: a server that is stopped twice is stopped.
- A laptop that answers `would_erase`, or `no_way` with the words that the server's group would replace it, ends the
  stop as `not_stopped`. It looked at the server as it is now (§5.3), and the start key can see neither.
- When no way is left but a laptop that sleeps, the stop waits for it until the end of the step. An order for a stop
  never begins after that end: it could hit a server that works again.
- There is a stop only for a server that can be started again: with a laptop that has adopted it, awake or not, or with
  a start key that works.

### 11.3 Saving

**A server never goes off before it said that everything is with the router.** It ends its sessions first, so nothing of
an agent writes any more. Then it takes rounds: every synced folder, and the agents' conversations and settings, are
read and uploaded (without sessions of our own the folders alone, machine.md §1.10), and a round that finds new changes
is followed by another one. So is a round that a large file left
since it changed while it went up (state.md §4.1). While something writes all the time (a log, a database), the last
round is one that began `powerSaveStallMs` or more after the first one ended: what came during a long upload still gets
its look. Then the last whole version of a file that this stop sent counts as saved, and a file of which none got
through is left.

Files are left, too, when an upload was refused twice in a row, or when no byte got through for `powerSaveStallMs`. A
used-up day is such a refusal, as a full router is (files-api.md §1). While the router does not answer at all, the server
goes on trying for `powerOffWaitMs`. A file that goes up only after the owner did something is left at once and holds up
nothing: a secret stands in it, its name or its size does not sync, or the server may not read it. `left` has their
number and size, the first `powerLeftNamesMax` names as `<folder>/<path>`, and a digest over all of them: the SHA-256 of
one line `<folder>`, NUL, `<path>`, newline for each, sorted by bytes. What the agents keep has a name for each agent:
`conversations and settings of Claude Code/`, `conversations of OpenCode/`. A folder that nobody could look through is one
file whose name ends in `/` (`demo/`), before all others in both. What is in it is not known, so a yes to it covers
everything in it. What happens then depends on the disks:

- **They survive a stop** (`localDisks: "no"`): the router sends `leftOK: "any"` with `save`. The server says `saved`
  with `left`, the stop goes on, and the card says how many files wait on the server. They are uploaded after its next
  start, once the router has room for them (files-api.md §3.3). While it has none, the card and the command say that they
  stay there until it has.
- **They do not, or nobody knows:** the server says `stalled` and the stop ends as `not_stopped`, class `would_erase`,
  with the files. Only a new Stop whose `loseLeft` is exactly this digest goes on without them. One file more is another
  digest, and asks again. The card and the command say when the router has no room for them.

**Big files that go from device to device** (data-moves.md) count too, although the router never has their bytes. When the
sessions have ended, the server looks for them at once, without the time that a file otherwise rests, and tells the router.
Then it asks which of them no other device has (`data.only`). Those that come to a computer hold the stop up, and the bytes
of any big file that move, or that the look reads, are progress like those of an upload. The others are left and hold up
nothing: no computer is awake, there is no way or no room, nobody wants them, or none of their bytes moved for almost
`powerSaveStallMs`. They are in `left` with their paths, so what follows is the same: on disks that survive, the server
goes off and its page names them and says that they come when it is on again; on others only the owner's yes goes on.

What the owner left out of the sync (sync.md) is not counted. Nor is a space that never came to this server, since it is
too large for its disk (machine.md §1.3). One of which files are there is saved like every other, also while the disk is
full. On a server whose disks a stop erases, `eraseOK` says yes to that.

**Right before `saved` the server says what only its disk has** (D-765), since nobody can ask it once it is off. It
registers every session whose `behind` changed (stream.md §7.5): one of which a part stayed goes to no other device
without it, and one of which all went up is free. It also sends a `device.status` when something began or ended to wait
for room or for the day since the last one (stream.md §7.6).

### 11.4 Going off

`off` in the record always needs that the server's connection is closed: one that talks to the router is not off,
whatever anybody says of it. A connection that was silent for `offlineAfterMs` counts as closed, since the platform can
keep one open for hours after its server lost its power. Besides that somebody has to say that it goes off.

- **The server's own helper** (`off`): then it is `off` at once. Its host can still hang in its shutdown. So the state
  is read after `powerOffWaitMs`, or when the next laptop wakes after that, and `not_stopped` says that it runs. A read
  that fails is made again after `powerOffWaitMs`, until `powerStartMaxMs` after `off`.
- **A laptop or the key** (`ok` or `already`): that comes while the server still goes down, and can be Azure's billed
  stop. The router has the state read every `powerReadEveryMs`, first by another laptop than the one that stopped it,
  at Azure also with the key, and `off` waits for the read `stopped`. Azure's `stopped_billed` is not off: the stop goes
  out again. Where nobody can read, the word is enough.
- After `powerOffWaitMs`, with an order that arrived or can have arrived, the server is `off` unless the last read said
  that it runs, starts, or is stopped and billed. The closed connection of a server that said no `hello` since its start
  shows nothing, so that one needs the word. An `off` that rests on the closed connection alone is read later, as after
  the helper's word.
- `off` and `restart` carry `notAfter`, `powerOffWaitMs` after the step began.

### 11.5 Programs that an agent started

A session that ends takes its own programs with it. What an agent started to go on by itself (a training run, a server)
is a program: a process of the user `luna` that outlived what started it, or that left the process session of its agent.
What an agent started before its first message is a part of it, also in a process session of its own, such as OpenCode's
own server. What a reply left running below that is a program.
Of a program and its children only the program counts, and a shell has the name of what it runs. What began in a reply
that still runs belongs to the reply. `gpg-agent`, `dirmngr` and `dbus-daemon` do not count: they start again when
something needs them. The server reports the ones that run longest, at most `powerProgramsMax`, by their own name and
start, never their arguments: those can hold a secret.

- `POST .../stop` without `endPrograms` for a server that reports some gives `409 machine_busy` with `programs`.
- The server looks before it ends anything, since the end of a session can end them too, and again when it has saved.
  Programs that nobody agreed to end stop the stop. `endPrograms` covers all of them, also one that began after the
  question.
- The server looks every `powerProgramsEveryMs`, and at each `save`, and reports what changed. It has renewed its report
  before it says `busy`, so a report that comes after that word is newer than the word, and the page shows its programs.
- A session that the owner continued in a terminal on the server is a program too, by the agent's own name: Lunafold
  did not start it and cannot tell when its reply ends. The Stop asks once.
- **A job is one program** (jobs.md §1): with all that it started, under its own name and with its own start, as its JobRef
  has it (jobs.md §10), for as long as it runs. Its keeper and the helper that reads the jobs are none, and a start that
  still waits is none. With `endPrograms` the server ends its jobs at `save`, after its sessions and before the first
  round of §11.3, as the owner's Stop with `machineJobsStopS` for each: so what a job saves at its end goes up with the
  rest, and its record says that the owner ended it.
- **Lunafold's own programs are none of them.** The databases that it started for the projects (environment.md §7) are known
  by the process ids in their files together with their names. No step ends them: they end with the runner, after the last
  agent, and the next message of their project starts them with their data. A database that an agent started counts. A
  child of the runner that is no session's agent is a command of Lunafold's with all that it started, for as long as it
  runs: an install, which `save` ends, or the question to an added agent who it is and whether somebody is signed in.

## 12. A start and a restart

### 12.1 The ways

1. **computer**: an awake laptop that has adopted the plan. At home it sends the packet (§7), and it has to be on the
   server's own network: `unreachable` leads to the next laptop;
2. **key**: the start key, at AWS and Azure.

A start that a laptop asked for with its own token runs on that laptop alone. Without a way that works right now the
answer is `409 invalid_state` with `state: "no_way"`, and the card says that a computer has to be awake.

### 12.2 The order

| State | Event | Then |
|---|---|---|
| `off`, `not_started`, or `on` or `not_stopped` and not connected | Start | `starting` by the first way |
| `starting` | `ok` | waits for the server, and has the state read after `powerOffWaitMs`: `stopped` means that it went off again, and leads to the next way |
| `starting` | `already` | waits for the server, and has the state read every `powerReadEveryMs`: it can still be on its way down, and after `stopped` the start goes out again |
| `starting` | a provider's `busy` | it did nothing yet: the same way again after a read `stopped`, and without a reader after `powerReadEveryMs` |
| `starting` | this way surely failed | the next way; without one `not_started` with its class and the provider's words |
| `starting` | `timeout`, `unreachable` after the command began, or no answer | nobody knows. The router has the state read; only `stopped` leads to the next way, and `hello` ends it as always |
| `starting` | `hello` with another boot id than before the stop | `on`. The waiting sessions go on (modes.md §8) |
| `starting` | `hello` with the boot id of before | it did not go off, or not yet: it stays `starting` for at most `powerOffWaitMs`, then it is `on`; a restart is `not_stopped`, `timeout`. Until the provider says otherwise it was never off, so a Stop saves first |
| `starting` | no `hello` for `powerStartMaxMs` | `not_started`: the provider's last word, else `timeout` |
| `not_started` | `hello` | `on` |
| `starting` | Stop | kept as `next`; a Start takes it back. After `hello` it is a stop like any other |

**One order at a time.** Two taps start a server once: a Start while it starts changes nothing. After an answer that
nobody knows, no second start leaves before a read: at a server that costs by the hour, two starts may be one too many.

**A Stop before the server is there.** It ran nothing of the owner's when it was off before this start, or when a start
answered `ok`. Then there is nothing to save, and once the start's answer is there the stop goes to `going_off` by a
laptop or the key; `would_erase` holds. A `hello` in that moment makes the next way save first. A server that only lost
its connection can hold work: there the Stop waits for the `hello`, and without one it ends as `not_stopped`,
`unreachable`.

**A start that did not end well can run all the same.** After `ok`, `already`, `timeout` or `unreachable` the server may
be on and cost money without a word to the router, also in the starts after that one. So may a server that did not stop
before this start, one that only lost its connection, and one whose `off` rests on a closed connection alone (§11.4).
`not_started` then says `mayRun`, and there is a Stop by the rule above. A page says "It may be running" beside the
reason, whatever the start failed on, but not beside `no_capacity` or `not_found`. After a read `stopped` or `gone`, or
a refused start whose answer names such a state, nothing runs.

### 12.3 A restart

Save, then the helper's `restart`. It is for a server with `comesBack`, with or without a plan. A restart erases no
disk, so files that stall wait there (`leftOK: "any"`) and nothing asks about an erase. The record is `stopping` and
then `starting`, both with `restarting`. Another boot id is `on`. There is no other way than the helper: a stop and a
start through the provider could end without a server (`no_capacity`).

**For a graphics driver** (D-973, D-979). When a server that is `on` or `not_stopped` and connected reports `gpu` with
the state `restart` and `restart: "now"` (stream.md §7.6), and its helper may restart it, the router begins this restart
by itself, without `endPrograms`. It does so once for each `gpu.at`, and keeps that number beside the record. With
programs that run it begins nothing, and looks again at the next report. With `restart: "owner"` it only offers it.

- **Nobody tapped it, so nobody hears of it when it does not come.** The order says `idle`, and the helper asks the
  card's unit whether the server is still new and unused (§6.3). Without that yes, and with everything else that would
  give `not_stopped`, the server is `on` again. The unit changes its line to a restart that waits for the owner.
- **Programs that began meanwhile come first:** the server is `on` again, and the restart comes with the first report
  that names none.
- **A tap makes it the owner's.** A Restart of his while this one is on its way counts from then on, with what he agrees
  to, and he hears how it ends.

While `gpu` says `unavailable` with the reason `next_kernel_incomplete`, `can.restart` is false and a restart gives
`409 invalid_state` with `state: "next_kernel_incomplete"`: the kernel that starts next is not whole. Where the helper
finds that only at the end (`busy` with `next_kernel`), the server is `on` again, and `gpu` says why. A Stop stays
possible. A page and `lunafold stop` show the line of `gpu` first and ask, since the next start boots that kernel. `--yes`
does not answer this question.

## 13. Who adopts a server

A laptop adopts a plan (§5.1) by itself when it can show, with what it knows itself, that the plan names the server that
the owner added:

- **It reached the server itself.** Setup keeps the address that this computer used (`own.host` in
  `~/.lunafold/setup-state.json`). The laptop looks its name up itself, for an alias of the ssh configuration the host
  name that `ssh -G` gives, and one of the public addresses that the provider shows for the server is one of these.
- **The tag is there already** (§5.1).
- **At home,** the server's card answers on the laptop's own network (§7, `yes`).

It looks when `machine.plans` brings a plan that it has not adopted, and again after `powerAdoptRetryMs` when the last
look ended in `not_signed_in`, `no_tool`, `unreachable`, `timeout`, `not_adopted` or `not_tagged`: the owner can sign in
or install the tool, and another laptop of his can write the tag. It says nothing about any of this: the owner has asked
for nothing yet.

In every other case the owner decides, once, on this laptop: `lunafold start <name>` and `lunafold stop <name>` show the
name that the server has at the provider, with its id and its place, and ask. The yes is for these three: when the plan
names another server by the time it comes, the laptop adopts nothing (`not_adopted`). No page and no message of the
router can answer this question or bring an address into it: with a router in the wrong hands it is the only wall in
front of the owner's other servers.

`machine.plans` without a machine deletes nothing. Only `removed` does (§10.1): from then on the laptop runs nothing for
that machine, and takes its tags off in the background, again after `powerAdoptRetryMs` while that fails (§5.1). With
this word a router in the wrong hands can take servers away from a laptop, and never give it one.

## 14. Routes and what a page sees

| Route | Auth | Request | Response |
|---|---|---|---|
| `POST /v1/machines/{id}/stop` | owner; a laptop that has adopted the server | `PowerStopRequest` | `202 MachineStatus`; `409 would_erase`; `409 machine_busy` with `programs`; `409 invalid_state`: not connected, or with `state: "no_way"` no way that works right now; `409 machine_always_on`: no plan, or no way to stop it or to start it again |
| `POST /v1/machines/{id}/start` | owner (web: step-up); a laptop that has adopted the server | `{}` | `202 MachineStatus`; `403 step_up_required`; `409 invalid_state` with `state: "no_way"`; `409 machine_always_on` |
| `POST /v1/machines/{id}/restart` | owner | `PowerStopRequest` | `202 MachineStatus`; `409 machine_busy`; `409 machine_always_on`: no helper that may |
| `POST /v1/machines/{id}/start-key` | owner (web: step-up), admin | `{}` | §8.6 |

- `PowerStopRequest` = `{ "now"?: true, "eraseOK"?: true, "endPrograms"?: true, "loseLeft"?: "<digest>" }`.
- `/v1/machine/stop` and `/v1/machine/start` do the same while there is one server. When there are more, they answer
  `409 invalid_state {state: "several"}` and touch none: such a request names no server (D-614). `force` of
  `MachineStopRequest` counts as `now` and `endPrograms`.
- A Start needs an unlock, since it costs money. A Stop needs none: it saves first, and a Start brings all back. A Start
  that only takes back a stop needs none either.
- A machine's own token starts and stops nothing.

**`MachineStatus.power`** is a MachinePower: `{ "state": "on"|"stopping"|"off"|"starting"|"not_started"|"not_stopped",
"since", "step"?: "reply"|"saving"|"going_off", "restarting"?, "next"?, "waitsFor"?: [session id], "left"?: PowerLeft,
"can": { "start", "stop", "restart" }, "by": [PowerWay], "asleep"?, "provider", "noPlan"?, "erases"?, "programs"?,
"result"?: PowerError, "mayRun"?, "key": StartKeyState, "keyOffer"?, "keyError"? }`.

- `waitsFor` names the sessions whose replies the stop waits for, each as the owner sees it: for a new agent that has not
  answered yet, the session that it is to go on with (handoff.md §13).
- `can` and `by` say what works right now: `by` lists the ways of a stop while the server is on, in `going_off` the one
  that does it, else those of a start.
  `can.stop` also holds in `not_started` and `not_stopped` without a connection, when the server may run (§12.2).
  `asleep`: laptops have adopted the server and none of them is awake, so more would work with one.
- `left` stays with `off` when files wait on the server's disk, until its next `hello`.
- `mayRun` only with `not_started`: the server may run all the same, and cost money (§12.2).
- A machine's own token, which its agents can use, reads `result` and `keyError` with an empty `message`: a provider's
  words can name the owner's account.

The older fields follow, for a page that does not know `power`:

| `power.state` | `state` | `alwaysOn` |
|---|---|---|
| `on` | as before: `ready`, `starting` or `offline` | `false` only when a way to stop the server and a way to start it again exist; a laptop that sleeps counts |
| `stopping` | `stopping` | the same |
| `off` | `stopped` | the same |
| `starting` | `starting` | the same |
| `not_started` | `failed` | the same |
| `not_stopped` | as `on` | the same |
