import axios, { parseAxiosError } from '@/portainer/services/axios/axios';

interface Named {
  ID: number;
  Name: string;
}

export interface Feature {
  ID: string;
  Name: string;
  Group: string;
  AdminOnly: boolean;
  Requires: string[] | null;
}

export interface Target {
  Kind: 'stack' | 'service' | 'container' | 'network' | 'image' | 'volume';
  ID: string;
  EndpointID?: number;
  Service?: string;
  // null inherits from the role. [] deliberately grants nothing.
  Permissions?: string[] | null;
}

export interface AccessRole extends Named {
  Enabled: boolean;
  Version: number;
  Description: string;
  Permissions: string[];
  Scope: 'all' | 'selected' | 'none';
  Resources: Target[] | null;
}

export interface Domain {
  ID: number;
  Endpoints: number[];
  Mode: 'legacy' | 'comparison' | 'enforced';
  Roles: AccessRole[] | null;
  Assignments: Record<number, number> | null;
  Selections: Record<
    number,
    { TeamID: number; RoleID: number; Pending: boolean }
  > | null;
  Snapshot: string;
}

export interface Decision {
  Status: 'allowed' | 'denied' | 'blocked';
  Reason: string;
  RoleID: number;
  RoleName: string;
  Sources: number[] | null;
  SelectedTeamID: number;
}

export interface Check {
  Mode: Domain['Mode'];
  Decision: Decision;
  Legacy: { EndpointID: number; Role: string; Explicit: boolean }[] | null;
}

interface Member {
  TeamID: number;
  UserID: number;
  Source: string;
}
export interface AccessData {
  Revision: number;
  Environments: (Named & { DomainID: number; GroupID: number })[];
  Users: (Named & { Admin: boolean })[];
  Teams: Named[];
  Members: Member[];
  External?: Member[];
  Pending: Member[];
  Features: Feature[];
  Templates: AccessRole[];
  Stacks: (Named & { EndpointID: number })[];
  Domains: Domain[];
  Decisions?: Record<number, Record<number, Decision>>;
}

export interface Assignment {
  EndpointID: number;
  TeamID: number;
  RoleID: number;
}

export interface Change {
  Action:
    | 'role.create'
    | 'role.update'
    | 'role.delete'
    | 'assign'
    | 'select'
    | 'member.add'
    | 'member.remove'
    | 'member.reject'
    | 'compare'
    | 'enforce'
    | 'discard'
    | 'rollback'
    | 'link';
  EndpointID?: number;
  Role?: AccessRole;
  TeamID?: number;
  RoleID?: number;
  UserID?: number;
  Assignments?: Assignment[];
  Selections?: { EndpointID: number; UserID: number; TeamID: number }[];
  Reason?: string;
}

export interface Preview {
  Token: string;
  RequiresAcknowledgement: boolean;
  Warnings: string[] | null;
  Changes:
    | {
        EndpointID: number;
        UserID: number;
        Before: string;
        After: string;
        Reason: string;
      }[]
    | null;
  Automation:
    | {
        EndpointID: number;
        StackID: number;
        Name: string;
        Kind: string;
        Impact: string;
      }[]
    | null;
  Domain?: Domain;
}

export interface Review {
  change: Change;
  label: string;
}

export interface PanelProps {
  data: AccessData;
  domains: Domain[];
  review(change: Change, label: string): void;
}

export async function loadAccess() {
  const { data } = await axios.get<AccessData>('/roles/assignments');
  // Empty slices are encoded as null by the Go API.
  return {
    ...data,
    Users: data.Users || [],
    Teams: data.Teams || [],
    Members: data.Members || [],
    Pending: data.Pending || [],
    Templates: data.Templates || [],
    Stacks: data.Stacks || [],
    Features: data.Features || [],
    Domains: data.Domains || [],
    Environments: data.Environments || [],
  };
}

export async function postAccess<T>(
  action: 'check' | 'preview' | 'apply',
  payload: unknown
) {
  try {
    return (await axios.post<T>('/roles/' + action, payload)).data;
  } catch (e) {
    throw parseAxiosError(e, 'Access request failed');
  }
}

export function groupDomains(
  data: AccessData,
  groupId: number,
  environmentId: number
) {
  const ids = new Set(
    data.Environments.filter(
      (e) =>
        (!groupId || e.GroupID === groupId) &&
        (!environmentId || e.ID === environmentId)
    ).map((e) => e.DomainID || e.ID)
  );
  return Array.from(
    ids,
    (id) =>
      data.Domains.find((d) => d.ID === id) || {
        ID: id,
        Mode: 'legacy' as const,
        Endpoints: data.Environments.filter(
          (e) => (e.DomainID || e.ID) === id
        ).map((e) => e.ID),
        Roles: [],
        Assignments: {},
        Selections: {},
        Snapshot: '',
      }
  );
}

export function nameOf(list: Named[], id: number) {
  return list.find((item) => item.ID === id)?.Name || '#' + id;
}

export function domainName(data: AccessData, domain: Domain) {
  return (domain.Endpoints?.length ? domain.Endpoints : [domain.ID])
    .map((id) => nameOf(data.Environments, id))
    .join(' + ');
}

export function sources(
  data: AccessData,
  domain: Domain,
  userId: number,
  change?: Change
) {
  const teams = new Set(
    data.Members.filter((m) => m.UserID === userId).map((m) => m.TeamID)
  );
  if (change?.UserID === userId && change.TeamID) {
    if (change.Action === 'member.add') teams.add(change.TeamID);
    if (change.Action === 'member.remove') teams.delete(change.TeamID);
  }
  const grants = { ...domain.Assignments };
  if (change?.Action === 'assign') {
    (change.Assignments || [])
      .filter((a) => a.EndpointID === domain.ID)
      .forEach((a) => {
        grants[a.TeamID] = a.RoleID;
      });
  }
  return data.Teams.filter((t) => teams.has(t.ID))
    .map((team) => ({
      team,
      role: domain.Roles?.find((r) => r.ID === grants[team.ID]),
    }))
    .filter(({ role }) => !!role);
}
