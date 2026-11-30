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

## Game mods

This project does not include or modify code from SPT/Tushonka or Fika. Fika
is licensed CC BY-NC-SA 4.0, which forbids commercial use; potato is meant to
stay a free tool for small private groups. Do not use it to run paid or
donation-funded servers.
