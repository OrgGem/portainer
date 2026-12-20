import { LockIcon } from 'lucide-react';

import { useIsPureAdmin } from '@/react/hooks/useUser';

import { Card } from '@@/primitives/Card';
import { Badge } from '@@/Badge';
import { Link } from '@@/Link';

import { useGitCredentials } from '../../../credentials/api';
import { repository } from '../../../credentials/providers';
import { SourceDetail } from '../../queries/useSource';

import { DetailField } from './DetailField';

interface Props {
  source: SourceDetail;
}

export function AuthWidget({ source }: Props) {
  const isAdmin = useIsPureAdmin();
  const auth = source.connection.authentication;
  const credentialId = auth?.credentialId;
  const credentials = useGitCredentials(!!credentialId);
  const credential = credentials.data?.find((item) => item.id === credentialId);

  return (
    <Card.Container>
      <Card.Header
        icon={LockIcon}
        title="Authentication"
        subtitle="Credentials used to connect to this source"
      />
      <Card.Body>
        <div className="grid grid-cols-2 gap-4">
          <DetailField label="Authentication Method">
            <Badge type={auth ? 'info' : 'muted'} data-cy="source-auth-method">
              {credentialId
                ? 'Saved credential'
                : auth
                  ? 'Manual'
                  : 'None (public)'}
            </Badge>
          </DetailField>
          {auth && (
            <DetailField label="Username">
              <span
                className="font-mono text-sm"
                data-cy="source-auth-credentials"
              >
                {credential?.username || auth.username || '—'}
              </span>
            </DetailField>
          )}
          {!!credentialId && (
            <DetailField label="Git credential">
              {isAdmin && credential?.canManage ? (
                <Link
                  to="portainer.gitops.credentials.item"
                  params={{ credentialId }}
                  data-cy="source-linked-credential"
                >
                  {credential.name}
                </Link>
              ) : (
                credential?.name || `Credential #${credentialId}`
              )}
            </DetailField>
          )}
        </div>
        {isAdmin &&
          auth &&
          !credentialId &&
          !source.connection.tlsSkipVerify &&
          repository(source.url) && (
            <Link
              className="mt-3 inline-block"
              to="portainer.gitops.credentials.new"
              params={{ sourceId: source.id }}
              data-cy="source-save-credential"
            >
              Save as credential
            </Link>
          )}
      </Card.Body>
    </Card.Container>
  );
}
