# Schemas

This directory holds the JSON Schemas (draft 2020-12) for Lemano's file
formats: target files, discovery documents, generations, and the
declaration of a kind (`kind.yaml`, in `kind.json`). Lemano
validates its input and its records against them, and other tools can use
them to read or produce the same formats.

Unlike the rest of the repository, everything in this directory is
licensed under the [Apache License 2.0](LICENSE), so the
schemas can be used by software under any licence.

The schemas are added as each format is implemented.
