# Power: stopping and starting an own machine

Implemented by: A3 (`app/internal/runtime/`: `hostfacts`, `hosthelper`, `machinepower`, `wakelan`, `startkey`), B1
(`router/src/control/startkey/`). Protocol v1. Limits are config.md §9 names, decisions are in DECISIONS.md §53, and
the public pages behind every provider fact are in §9.

An own machine (machine.md §6) is a server that the owner rents or keeps at home. Lunafold may stop it and start it
again, and only when the owner asks. It never creates, resizes or deletes a server.

**Not switched on yet.** This file defines the pieces. No command, message or screen uses them: an own machine stays
always on (machine.md §4, modes.md §8), and the router takes no start key while its secret is not set (§8.2).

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

Models come from `/sys/class/nvme/*/model`. A GPU is a PCI device of class `0x03` from vendor `0x10de` or `0x1002`. An
entry of AWS's mapping can be for a disk that this size does not have, so only the older servers on Xen, where nothing
says it better, go by the mapping.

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
  snapshot. It gets no facts at all: with the old ones a stop would go to the server that it was made from. AWS's older
  servers, on Xen, do not have their id in their files, so there a second server is not noticed.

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
for one that would start without Lunafold (no `comesBack`, §1.5), and at home for one on Wi-Fi or with `wake: "no"`.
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

### 5.1 The tag

The server carries a tag at its provider: `lunafold` with the machine's device id as its value (`POWER_TAG`); at
DigitalOcean, whose tags have no value, `lunafold:<device id>`. Lunafold writes it once, when the owner adds the
machine. **Every start and stop first reads the server** and runs only when the tag is there. At home the card's MAC
address takes the tag's place.

The plan's id comes from the server itself, and a server that somebody took over, or that was made from an image, can
name another one of the owner's. So a laptop takes a plan (`Adopt`) only after it read the server, and changes nothing
until something shows that it is the one the owner means:

- a public address that the provider gives for it is the one the owner reached it at, or the one it connects to the
  router from. A private address shows nothing: many networks give out the same ones;
- or the owner confirms it by the name that it has at the provider. Until then the answer is `not_adopted`, with that
  name in its words;
- at home the laptop is on the server's own network for sure (`yes` in §7); else `unreachable`.

A server with the tag of another machine is `not_tagged`, with that machine's id in the words, unless whoever asks
says that the other machine is gone. A sign-in that sees the server and may not tag it gives way to another one that
may. The laptop then reads the tag back, for at most `powerReadTimeoutMs`, and only then keeps the plan.

### 5.2 What a laptop keeps

`~/.lunafold/state/power.json` (0600) holds, per machine, the plan, the tool's absolute path and the name of the
sign-in in that tool (an AWS profile, a gcloud configuration, an hcloud or doctl context). A laptop runs commands only
for a plan in this file, and builds each argument list itself from §5.4.

Whoever asks for a start or a stop names the machine and the plan's hash (`PowerPlan.Hash`): the SHA-256 of the
canonical JSON (sorted keys, no spaces, absent fields left out) of `machineId`, `provider`, `id`, `region`, `zone`,
`project`, `account` and, at home, the card's `mac`. Another hash is `not_adopted`. The size, the disks and the card's
network are not in the hash: they change while it stays the same server, and a laptop then takes the new ones over
(`Update`), never another id. So the worst that a router in the wrong hands can do is stop or start a server that the
owner added on this laptop, and, since the owner's yes to an erase comes through it too, erase that server's local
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
    with it, so the order would go out hours later. A command that runs already is not covered by this: whoever
    switches the pieces on ends it before the computer sleeps (handoff.md §3).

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

| `provider` | Tag, with `M` the machine's device id | Sign-ins |
|---|---|---|
| `aws` | `aws ec2 create-tags --resources ID --tags Key=lunafold,Value=M --region R S` | `aws configure list-profiles` |
| `gcp` | `gcloud compute instances add-labels ID --labels=lunafold=M --zone Z --project P S --quiet` | `gcloud config configurations list --format=value(name)` |
| `azure` | `az tag update --resource-id ID --operation merge --tags lunafold=M --output none` | none: the id names the subscription |
| `hetzner` | `hcloud server add-label --overwrite ID lunafold=M S` | `hcloud context list --output noheader --output columns=name` |
| `digitalocean` | `doctl compute droplet tag ID --tag-name lunafold:M S` | `doctl auth list`, without its ` (current)` |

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
asks. It can do two things: say whether the host is busy, and power the host off.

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

### 6.2 The pieces

`lunafold runner helper script|path|service --name <container> [--poweroff yes|no|wakes:<card>]` prints each file for
the installer. The name follows the installer's rule for `--name`; `--poweroff` defaults to `no`.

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
  one at a time. `verb` is `check` or `poweroff`, and `id` is 1 to 40 characters of `[A-Za-z0-9_-]`. `when` says what
  may keep the host on: `idle`, anything else that runs there; `any` (the owner asked), only what might keep it from
  starting again. A `check` says what a `poweroff` with the same `when` would meet.
- The script moves whatever is at the path out of the folder and then reads it: only a regular file that root owns and
  that is not a link. It ignores a line that breaks the format or comes from the future.
- It acts on a request only in the first `hostAnswerMs` less 2 s, and looks at the age again right before it powers off.
  The runner waits `hostAnswerMs` and removes its request when it gives up, or when whoever asked it does. A request
  that the script has taken by then cannot be taken back: its answer is waited for. So nothing happens any more once
  the runner has given up, and a request left behind by a power cut never powers the host off at its next start.
- It writes its one line outside the folder and renames it to `result`: `idle <id>`, `busy <id> <reasons>`,
  `refused <id>` (not allowed on this host), or `off <id>`, and then it powers off with `systemctl poweroff`. An answer
  that cannot be left there powers nothing off. The runner takes only the answer to its own id.
- `poweroff ... idle` on a busy host answers `busy` and powers nothing off. `poweroff ... any` looks only at the last
  two reasons below, and at its own age.

| Reason | When |
|---|---|
| `login_session` | a login, or a program that one left running: every session of logind but a display manager's and the manager of a user's services |
| `other_container` | a running container that is not this machine's |
| `virtual_machine` | a running virtual machine of QEMU (libvirt, Proxmox), VirtualBox or VMware |
| `cpu_load` | a 1 or 15 minute load average of `hostBusyLoadHundredths` / 100 or more, whatever the number of CPUs |
| `gpu_use` | a GPU busier than `hostBusyGpuPercent`: `nvidia-smi`, or an AMD card's `gpu_busy_percent`; an AMD card that sleeps is not busy |
| `check_failed` | a check failed, printed no number or took too long, so the host counts as busy |
| `shutdown_lock` | a program holds systemd's shutdown lock, as apt does while it installs: a host cut off there may not start again |
| `wake_off` | under `wakes:<card>`, the card is not armed: `ethtool` has no `g` in `Wake-on`, or without `ethtool` the kernel's `device/power/wakeup` is not `enabled`. The setting can go back at a boot, and then no packet would start the server |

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

A laptop makes the key with the provider's own tool and the owner's own sign-in (§5.3), when the owner adds the
machine, and sends it to the router (§8.5). It keeps no copy, and the secret is never an argument, in a log or in a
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
for no other machine, server or key id. No route returns it, no log or error text holds it. Without the Worker secret
the router refuses a key with `409 start_key_unavailable`.

The router forgets a key with `DELETE` (§8.5), with the machine's device, when the machine is enrolled again (it can be
another server then), and at a recovery (auth.md §6), since whoever had the router may have had its keys. That deletes
the router's copy only. At the provider a laptop with the owner's sign-in deletes the key (`startkey.Remove`).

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

A check runs when a key is added, then every `startKeyCheckMs`. It passes only when the key can do both things and, as
far as the provider tells, no more:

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
was added, a failed check leaves it `checking` and runs again every `startKeyRetryMs`. After that, a check that fails
twice, `startKeyRetryMs` apart, makes it `failed` and raises the warning `start_key_failed`; one that passes makes it
`ready` and clears the warning. The warning names the machine and the class, not the provider's words, because the
machine reads warnings too. A check that is `unreachable` changes nothing; the next one runs as usual, after
`startKeyRetryMs` for a key that is `checking` or failed once, else after `startKeyCheckMs`. A `failed` key is still
checked every day.

### 8.5 Routes

| Route | Auth | Request | Response |
|---|---|---|---|
| `PUT /v1/devices/{id}/start-key` | admin | `StartKeyRequest` | `200 StartKeyStatus` after the first check: `ready` or `checking`; `422 start_key_refused` (`details`: PowerError), and nothing is stored; `422 invalid_request` for a field that breaks its pattern; `409 start_key_unavailable`; `404 not_found`: no such machine device |
| `GET /v1/devices/{id}/start-key` | owner, laptop | | `200 StartKeyStatus` (`state: "none"` without a key) |
| `DELETE /v1/devices/{id}/start-key` | owner (web: step-up) | | `204`, also without a key; `403 step_up_required`. Without the key a server that is off stays off until a laptop is on |

- The first check waits for the provider, and what the owner does meanwhile counts. The router stores nothing and
  answers `404 not_found` when the machine went, `401 unauthorized` when the caller's token was revoked (its laptop
  removed, a recovery), and `409 invalid_state` with `state: "start_key_changed"` when the key was removed or a newer
  one sent.
- `StartKeyRequest` = `{ "provider": "aws"|"azure", "id", "region"?, "account"?, "tenant"?, "keyId", "secret",
  "endsAt"? }`. `id` as in the plan. AWS: `region`, `account`, and the access key id and secret access key; `region` is
  one of the standard regions, `^(af|ap|ca|eu|il|me|mx|sa|us)-[a-z]+-[0-9]{1,2}$`. Azure: `tenant` and `endsAt`, and
  the client id and client secret.
- `StartKeyStatus` = `{ "state": "none"|"checking"|"ready"|"failed", "provider"?, "id"?, "addedAt"?, "checkedAt"?,
  "endsAt"?, "error"?: PowerError }`, never the key or its id. `error` is the last failed check.
- Adding and removing a key raise `security_event` (`start_key_added`, `start_key_removed`, with `deviceId`).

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
