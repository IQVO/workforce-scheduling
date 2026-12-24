package telemetry

import (
	"context"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// attendanceMetrics are the series of the attendance consumer and of the sweeper of the adherence: the counter of the
// messages by outcome, the instant the copy last changed, the stops nobody asked for and the passes of the sweeper.
type attendanceMetrics struct {
	messages    *prometheus.CounterVec
	lastApplied prometheus.Gauge
	stopped     prometheus.Counter
	sweepPasses prometheus.Counter
	sweptRows   prometheus.Counter
}

// attendanceOutcomes are the outcomes of the attendance consumer, the whole label set of its counter: those of the labour
// plan consumer and clamped, a fact that was ahead of the clock of this service and was applied as of now.
var attendanceOutcomes = append(slices.Clone(labourPlanOutcomes), "clamped")

func newAttendanceMetrics() *attendanceMetrics {
	return &attendanceMetrics{
		messages: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "workforce_scheduling_attendance_messages_total", Help: "Messages of the attendance consumer by outcome (applied, clamped, unmatched, duplicate, unknown, poison, retried); unmatched counts the facts that named no site.",
		}, []string{"outcome"}),
		lastApplied: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "workforce_scheduling_attendance_last_applied_timestamp_seconds", Help: "When the local copy of the attendance facts last changed (0 before the first).",
		}),
		stopped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_attendance_consumer_stopped_total", Help: "Times the attendance consumer ended on its own (a commit or a dead-letter write failed); the process exits right after, so the pod restarts.",
		}),
		sweepPasses: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_adherence_sweep_passes_total", Help: "Passes the adherence sweeper finished, empty or failed ones included: it moves while the loop is alive.",
		}),
		sweptRows: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "workforce_scheduling_adherence_swept_rows_total", Help: "Rows the adherence sweeper judged.",
		}),
	}
}

func (a *attendanceMetrics) collectors() []prometheus.Collector {
	return []prometheus.Collector{a.messages, a.lastApplied, a.stopped, a.sweepPasses, a.sweptRows}
}

// AttendanceObserver is what the attendance consumer reports into: it implements ports.ConsumerObserver over the series
// of the attendance consumer.
type AttendanceObserver struct{ a *attendanceMetrics }

// Attendance returns the observer of the attendance consumer and the sweeper.
func (m *Metrics) Attendance() AttendanceObserver { return AttendanceObserver{m.attendance} }

// MessageHandled counts one message of the attendance consumer by outcome (one failed attempt is "retried").
func (o AttendanceObserver) MessageHandled(_ context.Context, outcome string) {
	if !slices.Contains(attendanceOutcomes, outcome) {
		outcome = "other"
	}
	o.a.messages.WithLabelValues(outcome).Inc()
}

// Applied stamps the instant the local copy of the attendance facts last changed.
func (o AttendanceObserver) Applied(_ context.Context, at time.Time) {
	o.a.lastApplied.Set(float64(at.UnixNano()) / 1e9)
}

// ConsumerStopped counts one end of the attendance consumer that nobody asked for.
func (o AttendanceObserver) ConsumerStopped() { o.a.stopped.Inc() }

// SweepPass counts one finished pass of the sweeper and the rows it judged.
func (o AttendanceObserver) SweepPass(rows int) {
	o.a.sweepPasses.Inc()
	o.a.sweptRows.Add(float64(rows))
}
