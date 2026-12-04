package usecase

import (
	"context"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// WorkflowActorPrefix starts the actor of every change a workflow makes,
// followed by the workflow's name, so the audit log tells them apart from
// users' changes.
const WorkflowActorPrefix = "workflow:"

// WorkflowMissions reads and changes missions for workflows
// (MissionService).
type WorkflowMissions interface {
	Get(ctx context.Context, id string) (domain.Mission, error)
	Update(ctx context.Context, id string, p MissionPatch) (domain.Mission, error)
}

// WorkflowLogbook adds log entries for workflows (LogbookService).
type WorkflowLogbook interface {
	CreateEntry(ctx context.Context, e domain.LogEntry, uploads []FileUpload) (domain.LogEntry, []domain.LogFile, error)
}

// WorkflowTasks creates tasks, action tasks too, for workflows
// (TaskService).
type WorkflowTasks interface {
	CreateForWorkflow(ctx context.Context, t domain.Task) (domain.Task, error)
}

// WorkflowMissionUnits releases units for workflows (MissionUnitService).
type WorkflowMissionUnits interface {
	ReleaseUnit(ctx context.Context, unitID string) (domain.MissionUnit, error)
}

// WorkflowUnitAlarms sends alarms to units for workflows (UnitFeed).
type WorkflowUnitAlarms interface {
	SendAlarm(ctx context.Context, a domain.UnitAlarm) (domain.UnitAlarm, error)
}

// WorkflowPatients reads and links patients for workflows (PatientService).
type WorkflowPatients interface {
	List(ctx context.Context, f domain.PatientFilter) ([]domain.Patient, string, error)
	Link(ctx context.Context, id, missionID string) (domain.Patient, error)
}

// WorkflowServices are what workflows act through: the same use cases users
// write through, so validation and the closed-mission rules apply alike.
type WorkflowServices struct {
	Missions     WorkflowMissions
	Logbook      WorkflowLogbook
	Tasks        WorkflowTasks
	MissionUnits WorkflowMissionUnits
	Patients     WorkflowPatients
	// UnitAlarms is nil without a units server: sending an alarm then
	// fails.
	UnitAlarms WorkflowUnitAlarms
}

// workflowEffects implements domain.WorkflowEffects for one run of the
// workflow named name, attributing its changes to it. changed is called
// with the type and id of every entity it changes.
type workflowEffects struct {
	svc     WorkflowServices
	name    string
	changed func(entity domain.EntityType, id string)
}

var _ domain.WorkflowEffects = (*workflowEffects)(nil)

// noteChange calls changed, if set.
func (f *workflowEffects) noteChange(entity domain.EntityType, id string) {
	if f.changed != nil {
		f.changed(entity, id)
	}
}

// workflowContext returns ctx acting as the workflow named name, which holds
// every permission: admins write workflows, and a workflow runs on its own.
func workflowContext(ctx context.Context, name string) context.Context {
	all := make([]string, len(domain.GrantablePermissions))
	for i, p := range domain.GrantablePermissions {
		all[i] = p.Name
	}
	ctx = domain.WithActor(ctx, WorkflowActorPrefix+name)
	return domain.WithPermissions(ctx, domain.NewPermissionSet(all...))
}

func (f *workflowEffects) Mission(ctx context.Context, id string) (domain.Mission, error) {
	return f.svc.Missions.Get(workflowContext(ctx, f.name), id)
}

func (f *workflowEffects) UpdateMission(ctx context.Context, id string, p domain.WorkflowMissionPatch) (domain.Mission, error) {
	var mp MissionPatch
	if p.Status != nil {
		mp.Status = Set(*p.Status)
	}
	if p.OccurredEvent != nil {
		mp.OccurredEvent = Set(*p.OccurredEvent)
	}
	if p.ObjectName != nil {
		mp.AddressObjectName = Set(*p.ObjectName)
	}
	if p.Callee != nil {
		mp.Callee = Set(*p.Callee)
	}
	if p.CalleePhone != nil {
		mp.CalleePhone = Set(*p.CalleePhone)
	}
	mp.TagsAdd, mp.TagsRemove = p.TagsAdd, p.TagsRemove
	m, err := f.svc.Missions.Update(workflowContext(ctx, f.name), id, mp)
	if err != nil {
		return domain.Mission{}, err
	}
	f.noteChange(domain.EntityMissions, m.ID)
	return m, nil
}

func (f *workflowEffects) AddLogEntry(ctx context.Context, missionID, typeID, text string) (domain.LogEntry, error) {
	e, _, err := f.svc.Logbook.CreateEntry(workflowContext(ctx, f.name), domain.LogEntry{
		MissionID: missionID, TypeID: typeID, Text: strings.TrimSpace(text), Sender: "Workflow " + f.name,
	}, nil)
	if err != nil {
		return domain.LogEntry{}, err
	}
	return e, nil
}

func (f *workflowEffects) CreateTask(ctx context.Context, wt domain.WorkflowTask) (domain.Task, error) {
	t, err := f.svc.Tasks.CreateForWorkflow(workflowContext(ctx, f.name), domain.Task{
		MissionID: wt.MissionID, Name: strings.TrimSpace(wt.Name), Description: wt.Description,
		ScheduledAt: wt.ScheduledAt, Action: wt.Action,
	})
	if err != nil {
		return domain.Task{}, err
	}
	f.noteChange(domain.EntityTasks, t.ID)
	return t, nil
}

func (f *workflowEffects) ReleaseUnit(ctx context.Context, unitID string) (domain.MissionUnit, error) {
	mu, err := f.svc.MissionUnits.ReleaseUnit(workflowContext(ctx, f.name), unitID)
	if err != nil {
		return domain.MissionUnit{}, err
	}
	f.noteChange(domain.EntityMissionUnits, mu.ID)
	return mu, nil
}

func (f *workflowEffects) SendUnitAlarm(ctx context.Context, a domain.UnitAlarm) (domain.UnitAlarm, error) {
	if f.svc.UnitAlarms == nil {
		return domain.UnitAlarm{}, ErrUnitsUnavailable
	}
	return f.svc.UnitAlarms.SendAlarm(workflowContext(ctx, f.name), a)
}

func (f *workflowEffects) MissionPatients(ctx context.Context, missionID string) ([]domain.Patient, error) {
	ctx = workflowContext(ctx, f.name)
	filter := domain.PatientFilter{MissionID: missionID, IncludeClosed: true, Page: domain.Page{Limit: MaxPageLimit}}
	var out []domain.Patient
	for {
		page, next, err := f.svc.Patients.List(ctx, filter)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if next == "" {
			return out, nil
		}
		filter.Before = next
	}
}

func (f *workflowEffects) LinkPatient(ctx context.Context, patientID, missionID string) (domain.Patient, error) {
	p, err := f.svc.Patients.Link(workflowContext(ctx, f.name), patientID, missionID)
	if err != nil {
		return domain.Patient{}, err
	}
	if link, ok := p.Link(missionID); ok {
		f.noteChange(domain.EntityPatientMissions, link.ID)
	}
	return p, nil
}
