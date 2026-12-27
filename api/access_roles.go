package portainer

// AccessState is the revisioned standalone access configuration. Teams remain
// Portainer teams. Pending external memberships grant no membership or access.
type AccessState struct {
	Revision int
	Domains  map[EndpointID]*AccessDomain
	History  []AccessEvent
	Pending  []AccessMember
	External []AccessMember
}

type AccessDomain struct {
	ID          EndpointID
	DaemonID    string
	Endpoints   []EndpointID
	Mode        string
	Roles       []AccessRole
	Assignments map[TeamID]int
	Selections  map[UserID]AccessSelection
	Snapshot    string
}

type AccessSelection struct {
	TeamID  TeamID
	RoleID  int
	Pending bool
}

type AccessRole struct {
	ID                int
	Name, Description string
	Enabled           bool
	Version           int
	Permissions       []string
	Scope             string
	Resources         []AccessResource
}

type AccessResource struct {
	Kind, ID   string
	EndpointID EndpointID
	Service    string
	// StackID is derived from a verified binding for runtime checks only.
	StackID StackID `json:"-"`
	// Nil inherits role permissions. An explicit empty slice grants nothing.
	Permissions []string
}

type AccessMember struct {
	TeamID TeamID
	UserID UserID
	Source string
}

type AccessEvent struct {
	At                            int64
	ActorID                       UserID
	Action, Reason, Before, After string
	EndpointID                    EndpointID
	Revision                      int
}

type AccessDecision struct {
	Status, Reason string
	RoleID         int
	RoleName       string
	Sources        []TeamID
	SelectedTeamID TeamID
	Revision       int
}

type AccessFeature struct {
	ID, Name, Group string
	AdminOnly       bool
	Requires        []string
}
