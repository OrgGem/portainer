import { Users } from 'lucide-react';

import { useLoadState } from '@/react/portainer/access-control/EditDetails/useLoadState';

import { FormControl } from '@@/form-components/FormControl';
import { UsersSelector } from '@@/UsersSelector';
import { TeamsSelector } from '@@/TeamsSelector';
import { Widget } from '@@/Widget';
import { Alert } from '@@/Alert';

import { CredentialPayload } from './api';

type Access = Pick<CredentialPayload, 'userAccesses' | 'teamAccesses'>;

export function AccessFields({
  access,
  disabled,
  onChange,
}: {
  access: Access;
  disabled: boolean;
  onChange: (values: Partial<Access>) => void;
}) {
  const { users, teams, isLoading } = useLoadState();
  return (
    <Widget>
      <Widget.Title
        icon={Users}
        title="Access control"
        subtitle="Selected users and teams can link this credential to sources within its scope. Only administrators can manage it. Source permissions remain separate."
      />
      <Widget.Body loading={isLoading}>
        {users && teams ? (
          <>
            <FormControl label="Users" inputId="credential-users">
              <UsersSelector
                inputId="credential-users"
                disabled={disabled}
                dataCy="credential-users"
                users={users}
                value={access.userAccesses}
                onChange={(userAccesses) => onChange({ userAccesses })}
                placeholder="Select users"
              />
            </FormControl>
            <FormControl label="Teams" inputId="credential-teams">
              <TeamsSelector
                inputId="credential-teams"
                disabled={disabled}
                dataCy="credential-teams"
                teams={teams}
                value={access.teamAccesses}
                onChange={(teamAccesses) => onChange({ teamAccesses })}
                placeholder="Select teams"
              />
            </FormControl>
            {!access.userAccesses.length && !access.teamAccesses.length && (
              <p className="text-muted mb-0">
                Only administrators can link this credential.
              </p>
            )}
          </>
        ) : (
          <Alert color="warn">
            Unable to load users and teams. Existing permissions will be
            preserved.
          </Alert>
        )}
      </Widget.Body>
    </Widget>
  );
}
