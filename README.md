# pax-load

Existing Paxeer node builds depend on `github.com/paxeer-network/pax-load`, which remains available at its tags in this repository.

Find the maintained source in [tools/loadtest](https://github.com/Sidiora-Labs/paxeer-monorepo/tree/main/tools/loadtest) in the public monorepo.

Build with Go from that directory in a local copy of the monorepo.

```sh
go build -tags=purego -trimpath -o "$HOME/.local/bin/paxload" .
```

[Paxeer developer documentation](https://docs.paxeer.app)
