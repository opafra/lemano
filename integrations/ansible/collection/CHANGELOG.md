# Changelog

## 0.1.0 (unreleased)

- The `record` callback plugin: records each playbook run in Lemano's
  history, with each change attributed to its task, and moves the
  baseline after a successful run.
- Check mode: the `record` callback plugin compares each host with the
  playbook and prints, after the recap, what is in sync, drifted, missing,
  forgotten or not tracked, and warns about tasks with `check_mode: false`.
