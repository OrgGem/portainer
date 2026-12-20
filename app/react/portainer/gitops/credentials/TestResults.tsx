import { Alert } from '@@/Alert';
import { Badge } from '@@/Badge';

import { TestResult } from './api';

export function TestResults({ result }: { result: TestResult }) {
  return (
    <Alert
      color={result.success ? 'success' : 'error'}
      title={
        result.success ? 'Connection test passed' : 'Connection test failed'
      }
    >
      {result.results?.map((row) => (
        <div
          className="flex flex-wrap items-center gap-2 py-1"
          key={row.sourceId || row.url}
        >
          <Badge type={row.success ? 'success' : 'danger'}>
            {row.success ? 'Passed' : 'Failed'}
          </Badge>
          <span className="break-all">{row.url}</span>
          {row.error && <span>{row.error}</span>}
        </div>
      ))}
    </Alert>
  );
}
