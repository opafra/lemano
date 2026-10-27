# Test data of the Ansible import

`rich/` is an inventory (`hosts.yml` and `group_vars/`), and next to it what
a real ansible-core 2.21.5 and a real lemano print for it. The tests answer
from these files in place of Ansible; they are recorded, not written:

| File | What it is |
|---|---|
| `rich/list.json` | the output of `ansible-inventory --list -i rich` |
| `rich/evaluate.txt` | the output of the `ansible ... --module-name=debug` run that evaluates the hosts (the order of the hosts is whatever Ansible's forks gave) |
| `rich/imported.yaml` | what `lemano target import ansible -i rich` prints, without `--out`, run in `/work` with `HOME=/home/op`; the password reference names the inventory as `/work/rich`, which the tests replace with the path the file would write |
| `vault-password` | the vault password of `rich/group_vars/`, for these fixtures only (a file in `rich/` would be read as part of the inventory) |

To record them again, use the Ansible test image (`lab/images/ansible-runner`)
and a built `lemano`. In a container of that image, with the lemano binary
and `rich/hosts.yml` available:

```sh
export LC_ALL=C.UTF-8 HOME=/home/op
mkdir -p /home/op /work/rich/group_vars && cd /work
cp .../rich/hosts.yml rich/hosts.yml
echo 'dummy-vault-password-for-the-fixtures' > vault-password
ansible-vault encrypt_string --vault-password-file vault-password --name ansible_user -- vaulted-user > rich/group_vars/vaulted_users.yml
ansible-vault encrypt_string --vault-password-file vault-password --name ansible_ssh_private_key_file -- /keys/vaulted_key > rich/group_vars/vaulted_keys.yml
```

Then run `lemano target import ansible -i rich` with
`ANSIBLE_VAULT_PASSWORD_FILE=/work/vault-password`, and `ansible-inventory`
and `ansible` replaced by two scripts that run the real ones and keep what
they print (`ansible` when its first argument is `all`, so that `--version`
is not kept). `list.json` and `evaluate.txt` are those outputs and
`imported.yaml` is lemano's. Nothing else may be in `rich/`: every file of an
inventory folder is read as inventory.

`cfg/` is recorded the same way with its own `ansible.cfg`, and
`imported.yaml` here is the import of a saved `list.json` (`--from-json`).
