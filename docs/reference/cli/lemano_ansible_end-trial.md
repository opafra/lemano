# lemano ansible end-trial

Run lemano target end-trial on a host of an Ansible inventory

## Description

```text
Run lemano target end-trial on a host of an Ansible inventory, reached
with the inventory's own settings, with no target file to keep: it ends a
revert's trial that was left unfinished, undoing it (--undo) or keeping
it (--keep). Every flag but -i goes to lemano target end-trial, whose
output and exit code are this command's.
```

## Synopsis

```
lemano ansible end-trial [-i INVENTORY]... HOST --undo|--keep [lemano target end-trial flags]
```

## Examples

```sh
lemano ansible end-trial -i hosts.ini web1 --undo
lemano ansible end-trial -i hosts.ini web1 --keep
```

## Exit codes

See [exit codes](../lemano/exit-codes.md).

## See also

- [lemano ansible](lemano_ansible.md): the parent command
