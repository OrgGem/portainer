import { LinkIcon } from 'lucide-react';
import { useFormikContext } from 'formik';

import { Card } from '@@/primitives/Card';
import { FormControl } from '@@/form-components/FormControl';
import { Input } from '@@/form-components/Input';
import { SwitchField } from '@@/form-components/SwitchField';

import { SettingsFormValues } from './types';

export function EditConnectionDetailsWidget() {
  const { values, errors, setFieldValue, setValues } =
    useFormikContext<SettingsFormValues>();

  return (
    <Card.Container>
      <Card.Header
        icon={LinkIcon}
        title="Connection Details"
        subtitle="Source name, URL, and connection settings"
      />
      <Card.Body>
        <FormControl inputId="name" label="Name" errors={errors.name} required>
          <Input
            id="name"
            name="name"
            value={values.name}
            onChange={(e) => setFieldValue('name', e.target.value)}
            data-cy="source-name-input"
          />
        </FormControl>
        <FormControl
          inputId="url"
          label="Repository URL"
          errors={errors.url}
          required
        >
          <Input
            id="url"
            name="url"
            value={values.url}
            placeholder="https://github.com/org/repo"
            onChange={(e) =>
              setValues({
                ...values,
                url: e.target.value,
                credentialId: undefined,
              })
            }
            data-cy="source-url-input"
          />
        </FormControl>
        <SwitchField
          label="Skip TLS verification"
          name="tlsSkipVerify"
          disabled={values.mode === 'saved'}
          checked={values.tlsSkipVerify}
          onChange={(checked) => setFieldValue('tlsSkipVerify', checked)}
          data-cy="source-tls-skip-verify"
        />
      </Card.Body>
    </Card.Container>
  );
}
