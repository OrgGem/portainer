import { FormControl } from '@@/form-components/FormControl';
import { RadioGroup } from '@@/RadioGroup/RadioGroup';

import { AuthenticationValues, AuthenticationMode } from './authentication';
import { ProviderCredentialFields } from './ProviderCredentialFields';
import { SavedCredentialSelector } from './SavedCredentialSelector';

type Props = {
  values: AuthenticationValues;
  url: string;
  errors?: { username?: string; password?: string; credentialId?: string };
  keepExistingPassword?: boolean;
  onChange: (changed: Partial<AuthenticationValues>) => void;
};

export function GitAuthentication({
  values,
  url,
  errors,
  keepExistingPassword,
  onChange,
}: Props) {
  return (
    <>
      <FormControl label="Method">
        <RadioGroup<AuthenticationMode>
          name="authentication"
          options={[
            { value: 'none', label: 'None (public)' },
            { value: 'saved', label: 'Saved credential' },
            { value: 'manual', label: 'Manual' },
          ]}
          groupClassName="flex flex-wrap gap-x-5 gap-y-2"
          selectedOption={values.mode}
          onOptionChange={(mode) =>
            onChange({
              mode,
              credentialId: undefined,
              username: '',
              password: '',
            })
          }
        />
      </FormControl>
      {values.mode === 'saved' && (
        <SavedCredentialSelector
          url={url}
          value={values.credentialId}
          onChange={(credentialId) => onChange({ credentialId })}
          error={errors?.credentialId}
        />
      )}
      {values.mode === 'manual' && (
        <ProviderCredentialFields
          values={values}
          errors={errors}
          isEditing={keepExistingPassword}
          onChange={onChange}
        />
      )}
    </>
  );
}
