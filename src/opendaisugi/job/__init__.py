"""The job unit: a repeated piece of work as a graph of steps.

A job is a folder with a ``job.yaml`` and an ``envelope.yaml``. Each step is
a script, one model call, or a question to a person. Steps pass data as
files in the job's folder. Every run is recorded in ``runs/`` and journaled
as one trace.

- ``spec``: the job file, its checks and the step order.
- ``schema``: the part of JSON Schema a model's answer is checked against.
- ``run``: run a job, answer a waiting question, list the runs.
- ``improve``: turn a model step that repeats into a script, and back. It
  does nothing unless the ``self_improve`` setting is on.

The code is plain data and plain functions, so the Go port can follow it
line for line.
"""
