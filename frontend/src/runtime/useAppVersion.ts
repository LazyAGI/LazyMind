import { useEffect, useState } from 'react';
import { version as projectVersion } from '../../project-version.json';
import { numericAppVersion } from './appVersion';
import { getDesktopAppVersion } from './desktopBridge';

export function useAppVersion(): string | undefined {
  const [version, setVersion] = useState<string>();

  useEffect(() => {
    let active = true;
    void getDesktopAppVersion().then((installed) => {
      if (active) {
        setVersion(
          numericAppVersion(installed) ||
          numericAppVersion(import.meta.env.VITE_APP_VERSION) ||
          numericAppVersion(projectVersion),
        );
      }
    });
    return () => { active = false; };
  }, []);

  return version;
}
