# Third-party notices

`potato` is MIT licensed (see [LICENSE](LICENSE)). Binaries built from this
repository include third-party code under these licenses, among others:

| Component | License |
|---|---|
| [tailcat](https://github.com/tailscale/tailcat) | BSD-3-Clause |
| [Tailscale](https://github.com/tailscale/tailscale) (`tailscale.com`) | BSD-3-Clause |
| [wireguard-go](https://git.zx2c4.com/wireguard-go) | MIT |
| [gVisor](https://github.com/google/gvisor) | Apache-2.0 |

The full list of modules is in [go.mod](go.mod). Run `go mod download` and see
each module's LICENSE file for complete terms.

## Games and mods

potato forwards network traffic for whatever game server you point it at. It
doesn't include or modify any game's code, and each game's or mod's own
license and terms still apply when you use it.

Its first test target is SPT/Tushonka with the Fika mod. potato includes none
of their code; it only reads and writes the SPT launcher's server list on the
user's own machine. Fika is licensed CC BY-NC-SA 4.0, which forbids
commercial use, so don't use potato to run paid or donation-funded Fika
servers.
