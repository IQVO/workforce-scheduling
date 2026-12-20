# workforce-scheduling

`workforce-scheduling` is a bounded context of the warehouse-systems fleet (Generic subdomain, WMS tier). It
decides and publishes which associates are scheduled on which dated shift, within the site's work rules and each
associate's qualifications and availability, and shows whether that schedule covers the labour the plan
requires. It owns shift patterns and the dated shift calendar, the associate work profile, time off, work rules,
the work schedule, coverage, voluntary extra and short time offers, and schedule adherence. It does not own the
labour requirement (warehouse-planning), path assignment during a shift (workforce-management), standards and
performance (labor-performance), task dispatch (fulfillment-execution), or payroll, timecards, hiring and HR
records.

Status: scaffolded from warehouse-harness-template on 2026-12-19. No domain code, API or chart exists yet; the
README sections that document a runnable service are added with the code they describe.

## Disclaimer

This project is a domain-driven design study. It is not associated with, endorsed by or affiliated with any company, and it uses no company's code, data, logos or trademarks. All names, figures and examples are illustrative or synthetic.

## Documentation

| Page | What it holds |
|---|---|
| [ADR 0001](docs/adr/0001-workforce-scheduling-bounded-context.md) | The context, its canvas and boundaries |
| [ADR 0002](docs/adr/0002-scheduled-shift-key.md) | The `scheduled_shift_id` key and its additive migration |
| [ADR 0003](docs/adr/0003-local-copies-consumed-contracts-and-event-catalogue.md) | Planned events published and consumed |
| [ADR 0004](docs/adr/0004-decisions-and-behaviour-moves.md) | Decisions D1 to D9 and the behaviour that moves in |
| [ADR 0005](docs/adr/0005-shift-calendar-model.md) | The shift calendar model: patterns, scheduled shifts, DST rule, events |
| [ADR 0006](docs/adr/0006-application-layer-and-ports.md) | The application layer: ports, unit of work, events inside the unit, the test-only twin, the repository contract |
| [ADR 0007](docs/adr/0007-postgres-persistence.md) | Postgres persistence: schema, both offsets of a shift, the natural key backstop, the keyset index, the unit of work, what is not here yet |

## Architecture Decision Records

Seven ADRs under `docs/adr/` (indexed above).

## License

MIT, see [LICENSE](LICENSE).
