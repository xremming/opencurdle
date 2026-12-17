### OpenTofu plan

| Stack instance | Changes |
| --- | --- |
| `global/projects` | 1 to import, 2 to change |
| `dev/database` | **2 to replace (`terraform_data.r1`, `terraform_data.r2`), 5 to destroy (`terraform_data.a`, `terraform_data.b`, `terraform_data.c` and 2 more)** |
| `dev/cache` | 1 to forget (`terraform_data.old`) |
| `prod/network` | **1 to replace (`terraform_data.n`)** |
| `dev/web` | no changes; may change once `dev/cache` and `dev/database` are applied |
| `dev/api` | failed |
| `prod/api` | not planned; may change once `dev/api` is applied |

Found 5 destroys and 3 replacements in 2 stack instances.

- `dev/database` replaces `terraform_data.r1`
- `dev/database` replaces `terraform_data.r2`
- `dev/database` destroys `terraform_data.a`
- `dev/database` destroys `terraform_data.b`
- `dev/database` destroys `terraform_data.c`
- `dev/database` destroys `terraform_data.d`
- `dev/database` destroys `terraform_data.e`
- `prod/network` replaces `terraform_data.n`

> 2 plans may change once the stack instances they need are applied: OpenTofu plans each stack against the current state of the stacks it needs, which does not include their planned changes yet. Apply them first and plan again to see the final changes.

Planning failed for 1 stack instance; the job's log has the errors.

<details>
<summary><code>global/projects</code>: 1 to import, 2 to change</summary>

```text
  ~ resource
```

</details>

<details>
<summary><code>dev/database</code>: 2 to replace (terraform_data.r1, terraform_data.r2), 5 to destroy (terraform_data.a, terraform_data.b, terraform_data.c and 2 more)</summary>

```text
  - resource
```

</details>

<details>
<summary><code>dev/cache</code>: 1 to forget (terraform_data.old)</summary>

```text
  . resource
```

</details>

<details>
<summary><code>prod/network</code>: 1 to replace (terraform_data.n)</summary>

```text
  -/+ resource
```

</details>
