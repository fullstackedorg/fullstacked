# A box for agents

_In development._ The FullStacked CLI in a container: a computer of their own for your coding agents, with nothing else to install. Its image holds the CLI, a shell and `curl`: no git, no npm and no Node.js, since the CLI brings [git](cli.md#git-fullstacked-git), [npm](cli.md#packages-and-scripts-fullstacked-npm) and [tsc](cli.md#type-checking-fullstacked-tsc). You install your own agent in it, once.

## Build the image

The image isn't published yet. From a checkout of the repository, with the [CLI's archive](contributing/building.md) for Linux in `dist/cli`:

```bash
docker build -f platform/docker/Dockerfile --build-arg VERSION=<version> -t fullstacked dist/cli
```

## Start it

```bash
docker compose -f platform/docker/compose.yaml up -d
```

It runs [`fullstacked agent serve`](cli.md#coding-agents-fullstacked-agent) and comes back when Docker restarts. `FULLSTACKED_PORT` picks another port than 9000, and `FULLSTACKED_IMAGE` another image than `fullstacked`.

## Install your agent

Open a shell in the box:

```bash
docker compose -f platform/docker/compose.yaml exec agent bash
```

There, run your provider's own installer, then sign in with your subscription. For Claude Code:

```bash
curl -fsSL https://claude.ai/install.sh | bash
fullstacked agent login claude
```

`fullstacked agent list` shows what is installed and signed in, and each provider's install page.

To let your agents reach private repositories, sign in to their host once, in the same shell: `fullstacked git clone <url>` asks, then offers to save the answer.

Your agents commit as you once the box knows who you are:

```bash
fullstacked git config --global user.name "Your Name"
fullstacked git config --global user.email "you@example.com"
```

## Talk with it

From your computer, or the FullStacked app's shell on it:

```bash
fullstacked agent connect
```

Agents check their work in the box. To run a project yourself, have the agent push it, then clone or pull it where you want it, in the app's shell or with the CLI:

```bash
fullstacked git clone <url>
fullstacked <folder>
```

## What is kept

Two volumes outlive the container, so a new image doesn't lose anything:

| Volume     | In the box    | Holds                                                                      |
| ---------- | ------------- | -------------------------------------------------------------------------- |
| `home`     | `/home/agent` | The agents you installed, their sign-ins, their settings and conversations |
| `projects` | `/projects`   | The projects                                                               |

`docker compose down` keeps them. `docker compose down -v` deletes them, projects included.

## Who can reach it

The agent server has no login, and agents start with full permission **in the box**: its files, its network, and the accounts signed in there. The box is published to your computer only (`127.0.0.1`). Before opening it to a network, read [From another computer](cli.md#from-another-computer).
