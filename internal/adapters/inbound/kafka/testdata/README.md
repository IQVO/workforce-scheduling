# Pinned producer contract

`warehouse-planning.asyncapi.yaml` is a byte copy of `apis/asyncapi.yaml` of `IQVO/warehouse-planning` at its
`develop` branch (commit `ea7ef78` when it was taken). It is registered in `contracts/pinned.json`; the
`pinned-contracts` job fails when the copy differs from the producer's branch. Never edit it: refresh it with

```bash
gh api -H 'Accept: application/vnd.github.raw' \
  repos/IQVO/warehouse-planning/contents/apis/asyncapi.yaml?ref=develop \
  > internal/adapters/inbound/kafka/testdata/warehouse-planning.asyncapi.yaml
```

and fix what the contract tests report.

What this repo reads from it: the topic `warehouse.warehouse-planning.events`, the message `LabourPlanCommitted`
(type, dataschema `urn:warehouse:warehouse-planning:events:LabourPlanCommitted:v1`, key and subject
`site_id/shift_id/path_id`, the optional `shift_start` and `scheduled_shift_id`) and the examples of that message and
of `LabourPlanDriftDetected`, which the tests feed through the real decoder: the first is applied, the second is
ignored like every other type of the topic.
