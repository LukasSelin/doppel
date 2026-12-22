# Is a struct lookup worth an answer?

[types.md](types.md) tested a *list* of duplicate structs and the list failed
its gate. The project's owner then chose the smaller surface from
[the design brief](../docs/design/types.md): `doppel query` answers for a struct
on stdin, and nothing else shows structs. This page tests that one surface.

A lookup asks less than a list. A list has to interest somebody who asked for
nothing. A lookup answers a person who has just said which fields they need, and
says nothing when it has nothing.

## Pre-registration

Written and committed **before** any of the five codebases below was unpacked.
Nothing in this section may change after that. The result goes below it.

### The test

Take two releases of a codebase about two years apart. Every struct the newer
one has and the older one lacks was, at some point, about to be written. Look
each one up in the older release, and read whether the answer would have been
worth having. `TestLookups` in `internal/bench` does the replay.

| Codebase | Older | Newer |
| --- | --- | --- |
| `github.com/influxdata/telegraf` | v1.27.0 | v1.33.0 |
| `github.com/hashicorp/nomad` | v1.6.0 | v1.10.0 |
| `github.com/hashicorp/consul` | v1.16.0 | v1.21.0 |
| `github.com/argoproj/argo-cd/v2` | v2.8.0 | v2.14.0 |
| `github.com/cilium/cilium` | v1.14.0 | v1.17.0 |

They are archives from the Go module proxy, downloaded and not opened, picked
from the module names alone. sha256 of each, older then newer:

```
telegraf  fa834cf556ce0a66dae74eeee78d2e6342435776b7884e863cdd32855a37f993
          abd529093dc2c6e718b2cc9187461bac9152ec277b9fdf2c7e8dcd6425bd97c3
nomad     10188680186185b1842358fe2881ddc467c3e87b40c6df0c546dd09f6a08bfa1
          edfe5c8015a8049dcc4ed7cd749e3bc98a5a31010fc26223a485b5dcd8b0273d
consul    06d366e290b055421a6a91633743a9f355b7683a3dbe10ae67b27478ee97e399
          4b085bf0b0c4bb9bdf6953d91f5307dbd6ad9e8a25b0cf16c0acbe37753e5e17
argo-cd   62dfc748a8e3becb4be91002bb703f88bf75d846a0016eff6c8d72a9fd0bce00
          cf86f0a6998e78cb7dc63326ae3d182a9c14aacd6ea74d3dd2d46518b839d203
cilium    3ce304548bfa47c2c5a6283616b4311964ed25ac1b26a0aa48d3ee65f99c89b5
          1606f79a7fdd2d0405861118e3271cb0d3ca6dc5e2601372b1978ceb4278b9ac
```

### What is under test

`members.NewLookup` at `DefaultOptions()`: structs of three or more distinct
field names, tests and generated files left out, the new struct counted into
the name weights, every struct at 0.50 field overlap or more, closest first by
shared weight × overlap².

One rule is new. A struct with **more than 10** matches is answered with "this
is how this codebase writes one" instead of a struct to reuse. It was set on
kubernetes, where every list type is `TypeMeta`, `ListMeta` and `Items` and the
next one matches 59 structs.

### What was seen before this was written

The replay on three codebases that were already read, moby v27.0.3 → v28.5.2,
kubernetes v1.29.0 → v1.31.0, and doppel's own tree since 2026-10-10:

| Codebase | New structs | Silent | Moved | Convention | Answered |
| --- | --- | --- | --- | --- | --- |
| moby | 59 | 32 | 24 | 0 | 3 |
| kubernetes | 115 | 85 | 13 | 9 | 8 |
| doppel | 50 | 46 | 1 | 0 | 3 |

A quick reading of my own put 11 of those 14 answers on the useful side. The
rule about conventions was set on this output, so that number proves nothing.

### What is read

- A new struct whose first match is gone from the newer release is set aside.
  The declaration was moved or renamed, and nobody was writing a second one.
- Of the answered lookups, 10 per codebase, or all of them if there are fewer.
  They are drawn by a hash of their names.
- Of the convention answers, 3 per codebase, drawn the same way. These are
  reported and are not part of the gate.

Two readers get the same sheet: the new struct, the first answer and any others
shown, as source, with no score. One is a fresh agent that is not told what the
answers decide. The other is me. Neither sees the other's answers first.

The first answer is read as one of:

- **reuse**: the author had reason to use what is there. As it is, embedded,
  moved somewhere both can import, or with the shared fields pulled into one
  type.
- **related**: not one to merge, but the same data on the other side of an API,
  wire, storage or version boundary. The two will be converted or kept in step,
  and the author should know both exist.
- **noise**: the names coincide, or the fields run in parallel by nature.

### The gate

The lookup ships if, under **both** readings:

- at least **half** of the first answers read are reuse or related, and
- at least **one in five** is reuse.

With fewer than 20 answers to read in total, the test decides nothing and I say
so. If the gate fails, `doppel query` does not learn about structs in this pull
request, and the choice goes back to the owner with the numbers.

The bar is mine. It is lower than a report's would be because the person asked,
and the price of a wrong answer is a few lines read once.

## Result

Read on 2026-12-22. **The gate is met.**

| First answers, 44 read | Agent | Me | Needed |
| --- | --- | --- | --- |
| Reuse or related | 29 (66%) | 27 (61%) | half |
| Reuse | 22 (50%) | 20 (45%) | one in five |

The readers agreed on 47 of the 53 rows, and on useful or not for 42 of the 44
answers. Both called all 9 convention answers right. Both are agents, and a
person has still to check them.

### How often it answers

| Codebase | New structs | Silent | Moved | Convention | Answered |
| --- | --- | --- | --- | --- | --- |
| telegraf | 411 | 106 | 295 | 0 | 10 |
| nomad | 141 | 122 | 7 | 3 | 9 |
| consul | 101 | 76 | 8 | 6 | 11 |
| argo-cd | 36 | 31 | 0 | 0 | 5 |
| cilium | 512 | 448 | 37 | 13 | 14 |

Leaving out the moved ones, a lookup named something for 49 of 854 new structs,
about 1 in 17. Most of telegraf's moved rows are structs whose names went from
exported to unexported.

### What it found

- `experimental.idAllocator` in cilium is `service.IDAllocator` without the
  lock, comments included.
- consul's `otelaccesslogging.Target` and `GrpcService` are byte-identical
  copies from a sibling extension.
- nomad's `formatOpts` holds the five display flags two commands already hold.
  Its own comment says to share it.
- telegraf's `opensearch` output repeats 18 settings of `elasticsearch`.

The noise is mostly types that come in kinds: consul's CLI commands, nomad's RPC
requests, dependency-injection parameters. A lookup with fewer than eleven
matches of that sort is not caught by the convention rule.

### What the headline does not say

- **Four useful answers told the author nothing.** Three cilium structs were
  pulled out of the struct they matched, in the same change, and one telegraf
  struct is a rename. Without those four it is 25 and 23 of 40, still over half.
- **Whether other authors knew is not visible.** A copy with its comments intact
  was made by somebody looking at the original. The test says the answer is
  worth having, not that it would have changed the code.
- **The score matters.** I looked at this after the result, and it decides
  nothing here:

| Overlap | Answers | Useful, agent | Useful, me |
| --- | --- | --- | --- |
| 0.50 to 0.70 | 18 | 8 | 7 |
| 0.70 and over | 26 | 21 | 20 |

  The floor stays at 0.50. Raising it on this evidence would be tuning on the
  test, and the overlap is printed on every answer for the reader to weigh.

### What follows

`doppel query` answers for structs. The report, the hooks, the dashboard and the
snapshot still know nothing about them, and the post-edit hook stays off this
list: it interrupts somebody who did not ask, which is the list's problem again
and not what was tested here.

All five codebases have now been read, so a changed rule needs others.

<details>
<summary>All 53 readings</summary>

*Matches* is how many structs the older release had at 0.50 or more. The reason
is mine.

| Codebase | About to be written | First answer | Overlap | Matches | Agent | Me | Reason |
| --- | --- | --- | --- | --- | --- | --- | --- |
| argo-cd | `admin.Actions` | `project.Actions` | 1.00 | 6 | reuse | reuse | byte-identical copy, comment included, of a fixture struct that already exists five times |
| argo-cd | `admin.Context` | `project.Context` | 0.77 | 1 | reuse | reuse | all three fields are the account fixture's; one shared given-context would serve both |
| argo-cd | `repository.Chart` | `v1alpha1.ChartDetails` | 1.00 | 1 | related | related | Chart.yaml as parsed beside the API type it is turned into |
| argo-cd | `v1alpha1.ApplicationSetResourceIgnoreDifferences` | `v1alpha1.OverrideIgnoreDiff` | 0.57 | 2 | related | related | the same ignore rule in another resource's config, converted to the Application form by a method |
| argo-cd | `v1alpha1.KustomizeGvk` | `v1alpha1.ResourceRef` | 0.52 | 2 | noise | noise | group, version and kind name a kustomize type here and one live object there |
| cilium | `client.SharedConfig` | `client.Config` | 0.53 | 1 | reuse | reuse | five of seven settings are Config's own, pulled out so that both can hold them |
| cilium | `experimental.LBMapsConfig` | `lbmap.InitParams` | 0.84 | 1 | reuse | related | the same map sizes for the new control plane; both are filled from DaemonConfig and must agree |
| cilium | `experimental.idAllocator` | `service.IDAllocator` | 0.91 | 1 | reuse | reuse | the same allocator with the same comments, copied without its lock |
| cilium | `exporter.FileWriterConfig` | `hooks.FileRotationOption` | 0.83 | 1 | reuse | reuse | the same six rotation settings, already wrapped once for the same library |
| cilium | `ipam.IPStatistics` | `ipam.Statistics` | 0.77 | 1 | reuse | reuse | seven of eight counters are Statistics' own, pulled out per address family |
| cilium | `ipam.ipResyncStats` | `ipam.resyncStats` | 0.87 | 1 | reuse | reuse | nine counters of resyncStats, pulled out per address family |
| cilium | `k8s.ServiceNotification` | `k8s.ServiceEvent` | 0.83 | 1 | reuse | related | a ServiceEvent without its wait group, built from one field by field |
| cilium | `manager.reconcileDiffV2` | `manager.reconcileDiff` | 0.69 | 1 | related | reuse | a V2 fork with the same methods over a different key type |
| cilium | `multicast.ParamsIn` | `apis.params` | 0.56 | 2 | noise | noise | dependency-injection parameters |
| cilium | `v2alpha1.PeerConfigReference` | `model.FullyQualifiedResource` | 0.50 | 1 | noise | noise | a config reference and a live object share group, kind and name |
| cilium | `v2alpha1.CiliumBGPClusterConfigList` | `v2.CiliumClusterwideEnvoyConfigList` | 1.00 | 31 | convention | convention | a Kubernetes list type |
| cilium | `v2alpha1.CiliumBGPNodeConfig` | `v2.CiliumExternalWorkload` | 1.00 | 21 | convention | convention | a Kubernetes object type |
| cilium | `v2alpha1.CiliumBGPNodeConfigOverride` | `v2.CiliumClusterwideEnvoyConfig` | 1.00 | 18 | convention | convention | a Kubernetes object type |
| consul | `acl.IdentityRule` | `acl.ServiceRule` | 1.00 | 2 | noise | noise | ACL rules for two kinds of thing, parallel by design |
| consul | `apply.cmd` | `agenttokens.cmd` | 0.65 | 5 | noise | noise | every CLI command here has these fields |
| consul | `configentry.Config` | `operator.Config` | 0.58 | 1 | noise | noise | per-service gRPC server configs with their own Backend interfaces |
| consul | `decode.cmd` | `version.cmd` | 0.62 | 4 | noise | noise | every CLI command here has these fields |
| consul | `fsm.ShadowBoundAPIGatewayListener` | `structs.BoundAPIGatewayListener` | 0.55 | 1 | related | related | a decoding shadow of the type it embeds, which must follow its fields |
| consul | `otelaccesslogging.GrpcService` | `extauthz.GrpcService` | 1.00 | 1 | reuse | reuse | byte-identical copy in a sibling extension |
| consul | `otelaccesslogging.Target` | `extauthz.Target` | 1.00 | 2 | reuse | reuse | byte-identical copy in a sibling extension |
| consul | `resource.ReferenceKey` | `structs.IntentionMatchEntry` | 0.57 | 1 | noise | noise | partition, namespace and name are how anything here is addressed |
| consul | `structs.FileSystemCertificateConfigEntry` | `structs.InlineCertificateConfigEntry` | 0.84 | 1 | noise | noise | two published config entry kinds, parallel by design |
| consul | `templatedpolicyread.cmd` | `authmethodlist.cmd` | 0.70 | 10 | noise | noise | every CLI command here has these fields |
| consul | `exportedservices.cmd` | `read.cmd` | 1.00 | 29 | convention | convention | a CLI command |
| consul | `list.cmd` | `dc.cmd` | 0.56 | 12 | convention | convention | a CLI command |
| consul | `read.cmd` | `dc.cmd` | 0.56 | 12 | convention | convention | a CLI command |
| nomad | `command.ActionCommand` | `command.AllocExecCommand` | 1.00 | 1 | reuse | noise | a dispatcher that happens to carry the same three streams |
| nomad | `command.JobActionCommand` | `command.AllocExecCommand` | 1.00 | 1 | reuse | reuse | the streams and the exec code around them are copied from alloc exec |
| nomad | `command.formatOpts` | `command.PluginStatusCommand` | 0.89 | 2 | reuse | reuse | the five display flags both status commands already hold; the new type's own comment says to share it |
| nomad | `structs.AllocGetPauseStateRequest` | `structs.AllocStatsRequest` | 1.00 | 2 | noise | noise | RPC requests naming an allocation and a task |
| nomad | `structs.AllocPauseRequest` | `structs.AllocStatsRequest` | 0.60 | 1 | noise | noise | RPC requests naming an allocation and a task |
| nomad | `structs.ClientCSIControllerExpandVolumeRequest` | `structs.ClientCSIControllerDeleteVolumeRequest` | 0.54 | 1 | noise | noise | two RPC requests about one volume, each with its own needs |
| nomad | `structs.NamespaceConsulConfiguration` | `structs.NamespaceNodePoolConfiguration` | 1.00 | 1 | reuse | reuse | Default, Allowed and Denied with the same rules and the same doc comment, a second time |
| nomad | `structs.NamespaceVaultConfiguration` | `structs.NamespaceNodePoolConfiguration` | 1.00 | 1 | reuse | reuse | Default, Allowed and Denied with the same rules and the same doc comment, a third time |
| nomad | `structs.ScheduleStateReadRequest` | `structs.AllocRestartRequest` | 0.53 | 1 | noise | noise | RPC requests naming an allocation and a task |
| nomad | `nomad.ClientHostVolume` | `nomad.Alloc` | 1.00 | 17 | convention | convention | an RPC endpoint |
| nomad | `nomad.HostVolume` | `nomad.Alloc` | 0.53 | 14 | convention | convention | an RPC endpoint |
| nomad | `nomad.TaskGroupHostVolumeClaim` | `nomad.Alloc` | 1.00 | 17 | convention | convention | an RPC endpoint |
| telegraf | `common.OutputOptions` | `common.FilterOptions` | 0.77 | 1 | reuse | reuse | all of FilterOptions, which sits in the same package, plus three fields |
| telegraf | `inputs_jolokia.jolokiaAgent` | `inputs_cassandra.jolokiaAgent` | 0.73 | 1 | reuse | reuse | the same generated plugin config, copied from the cassandra migration |
| telegraf | `inputs_jolokia.jolokiaProxy` | `inputs_cassandra.jolokiaAgent` | 0.65 | 1 | reuse | reuse | twenty-odd common options copied from the cassandra migration |
| telegraf | `inputs_jolokia.metricConfig` | `inputs_cassandra.metricConfig` | 0.78 | 2 | reuse | reuse | the cassandra migration's metricConfig plus one field |
| telegraf | `inputs_jolokia.targetConfig` | `jolokia2.ProxyTargetConfig` | 1.00 | 3 | related | related | the TOML form of the client's target config |
| telegraf | `jolokia2_proxy.jolokiaProxyTargetConfig` | `jolokia2.ProxyTargetConfig` | 1.00 | 3 | related | related | the TOML form of the client's target config, converted field by field |
| telegraf | `modbus.metricDefinition` | `modbus.requestDefinition` | 0.53 | 1 | reuse | noise | two configuration styles of one plugin, each with its own rules |
| telegraf | `openmetrics.Parser` | `prometheus.Parser` | 0.69 | 1 | related | reuse | the prometheus parser's settings and most of its code, copied for a sibling format |
| telegraf | `opensearch.Opensearch` | `elasticsearch.Elasticsearch` | 0.63 | 1 | reuse | reuse | eighteen settings of the elasticsearch output, copied for a fork of the same product |
| telegraf | `s7comm.metricDefinition` | `basicstats.aggregate` | 1.00 | 10 | noise | noise | name, fields and tags are what a metric is |

</details>
