# Command reference

One page per command. They are written from the commands' own help (`make docs`).

| Command | Description |
|---|---|
| [lemano](lemano.md) | Discover Linux servers over SSH and keep their history |
| [lemano baseline](lemano_baseline.md) | Accept a generation as a target's baseline |
| [lemano diff](lemano_diff.md) | Show what changed between two generations of a target |
| [lemano discover](lemano_discover.md) | Run a discovery pass on targets |
| [lemano history](lemano_history.md) | Show a target's generations, and its passes and blind windows |
| [lemano init](lemano_init.md) | Create the store and its key |
| [lemano revert](lemano_revert.md) | Put a target's files and kernel parameters back to how a generation recorded them |
| [lemano secret](lemano_secret.md) | Store passwords and keys in Lemano's encrypted store |
| [lemano secret delete](lemano_secret_delete.md) | Remove a stored secret |
| [lemano secret list](lemano_secret_list.md) | List the stored secrets by name, never their values |
| [lemano secret set](lemano_secret_set.md) | Store a secret, replacing one of the same name |
| [lemano state](lemano_state.md) | List, show and export the recorded state of a target |
| [lemano state list](lemano_state_list.md) | List the objects a generation of a target holds |
| [lemano state pull](lemano_state_pull.md) | Write the declaration of a server from what was read on it |
| [lemano state show](lemano_state_show.md) | Show the attributes of one object of a target |
| [lemano summary](lemano_summary.md) | Show what changed on your servers, who did it, and what needs you |
| [lemano target](lemano_target.md) | List and show targets, re-pin a host key, confirm a new identity or end a trial |
| [lemano target confirm-identity](lemano_target_confirm-identity.md) | Accept a target's new machine identity |
| [lemano target end-trial](lemano_target_end-trial.md) | Undo or keep a revert's trial that nothing finished on a target |
| [lemano target list](lemano_target_list.md) | List the targets the store knows |
| [lemano target rekey](lemano_target_rekey.md) | Pin a target's new host key, given its exact fingerprint |
| [lemano target show](lemano_target_show.md) | Show one target: its last pass, schedule, connection and conditions |
| [lemano unlock](lemano_unlock.md) | Release a target's lock left by a command that is gone |
| [lemano verify](lemano_verify.md) | Check a target's hash chain |
| [lemano version](lemano_version.md) | Print the version of Lemano and of its formats |
| [lemano ansible](lemano_ansible.md) | Use Ansible inventories and passwords with lemano |
| [lemano ansible check](lemano_ansible_check.md) | Compare servers with what a playbook would do, in check mode |
| [lemano ansible codify](lemano_ansible_codify.md) | Propose the edits that make your roles describe your servers |
| [lemano ansible discover](lemano_ansible_discover.md) | Run lemano discover on the hosts of an Ansible inventory |
| [lemano ansible end-trial](lemano_ansible_end-trial.md) | Run lemano target end-trial on a host of an Ansible inventory |
| [lemano ansible export](lemano_ansible_export.md) | Write an Ansible project from what Lemano last read on servers |
| [lemano ansible import](lemano_ansible_import.md) | Turn the hosts of an Ansible inventory into targets |
| [lemano ansible revert](lemano_ansible_revert.md) | Run lemano revert on a host of an Ansible inventory |
