import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { format } from 'date-fns';
import { saveAs } from 'file-saver';
import { Check, Copy, Download, File, X } from 'lucide-react';

import { NEW_LINE_BREAKER } from '@/docker/helpers/logHelper';
import { EnvironmentId } from '@/react/portainer/environments/types';

import { Widget } from '@@/Widget';
import { Button } from '@@/buttons';
import { useCopy } from '@@/buttons/CopyButton/useCopy';
import { SwitchField } from '@@/form-components/SwitchField';

import {
  canFollow,
  DEFAULT_FILTERS,
  LogFilters,
  LogParams,
  LogSearchResult,
  olderParams,
} from './logSearch';
import { LogFiltersForm } from './LogFiltersForm';
import { LogOutput } from './LogOutput';
import { LogRow, toLogRows } from './toLogRows';
import { useLogSearch } from './useLogSearch';
import styles from './LogView.module.css';

type Props = {
  environmentId: EnvironmentId;
  containerId: string;
  containerName: string;
  nodeName?: string;
};

export function ContainerLogs({
  environmentId,
  containerId,
  containerName,
  nodeName,
}: Props) {
  const [filters, setFilters] = useState(DEFAULT_FILTERS);
  const [page, setPage] = useState<LogParams>();
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [wrapLines, setWrapLines] = useState(true);
  const [showTimestamps, setShowTimestamps] = useState(false);
  const [selected, setSelected] = useState(() => new Set<string>());

  const { query, following, resume, cancel } = useLogSearch({
    environmentId,
    containerId,
    nodeName,
    filters,
    page,
    autoRefresh,
  });
  const result = query.data;
  const lines = result?.lines;
  const rows = useMemo(() => toLogRows(lines || []), [lines]);

  const searching =
    resume.isLoading ||
    (query.isFetching && (!following || !result || query.isPreviousData));
  const error = resume.error || query.error;

  const outputRef = useStickyScroll(rows, filters.order === 'newest', [
    filters,
    page,
  ]);

  const toggle = useCallback((key: string) => {
    setSelected((current) => {
      const next = new Set(current);
      if (!next.delete(key)) {
        next.add(key);
      }
      return next;
    });
  }, []);

  function toText(items: LogRow[]) {
    return items
      .map((row) =>
        showTimestamps && row.time ? `${row.time} ${row.text}` : row.text
      )
      .join(NEW_LINE_BREAKER);
  }
  const copyAll = useCopy(() => toText(rows));
  const selectedRows = rows.filter((row) => selected.has(row.key));
  const copySelected = useCopy(() => toText(selectedRows));

  function show(nextFilters: LogFilters, nextPage?: LogParams) {
    cancel();
    setSelected(new Set());
    const unchanged =
      !nextPage &&
      !page &&
      JSON.stringify(nextFilters) === JSON.stringify(filters);
    setFilters(nextFilters);
    setPage(nextPage);
    if (unchanged) {
      query.refetch();
    }
  }

  return (
    <>
      <div className="row">
        <div className="col-sm-12">
          <Widget>
            <Widget.Title icon={File} title="Log viewer settings" />
            <Widget.Body>
              <LogFiltersForm value={filters} onSubmit={(f) => show(f)} />

              <div className={styles.toolbar}>
                <SwitchField
                  data-cy="log-auto-refresh"
                  label="Auto-refresh logs"
                  tooltip="Reloads the latest lines every 3 seconds. It pauses while searching a keyword, older pages or a closed time range."
                  checked={autoRefresh}
                  onChange={setAutoRefresh}
                />
                <SwitchField
                  data-cy="log-wrap-lines"
                  label="Wrap lines"
                  checked={wrapLines}
                  onChange={setWrapLines}
                />
                <SwitchField
                  data-cy="log-timestamps"
                  label="Display timestamps"
                  checked={showTimestamps}
                  onChange={setShowTimestamps}
                />
                <div className={styles.actions}>
                  <Button
                    size="small"
                    icon={Download}
                    data-cy="download-logs-button"
                    disabled={!rows.length}
                    onClick={() =>
                      saveAs(
                        new Blob([toText(rows)]),
                        `${containerName}_logs.txt`
                      )
                    }
                  >
                    Download logs
                  </Button>
                  <Button
                    size="small"
                    icon={copyAll.copiedSuccessfully ? Check : Copy}
                    data-cy="copy-logs-button"
                    disabled={!rows.length}
                    onClick={copyAll.handleCopy}
                  >
                    Copy
                  </Button>
                  <Button
                    size="small"
                    icon={copySelected.copiedSuccessfully ? Check : Copy}
                    data-cy="copy-selected-logs-button"
                    disabled={!selectedRows.length}
                    onClick={copySelected.handleCopy}
                  >
                    Copy selected lines
                  </Button>
                  <Button
                    size="small"
                    icon={X}
                    data-cy="unselect-logs-button"
                    disabled={!selected.size}
                    onClick={() => setSelected(new Set())}
                  >
                    Unselect
                  </Button>
                </div>
              </div>
            </Widget.Body>
          </Widget>
        </div>
      </div>

      <div className="row">
        <div className="col-sm-12">
          <div className={styles.status} role="status">
            {searching && (
              <>
                <span>Searching logs…</span>
                <Button
                  size="xsmall"
                  color="default"
                  data-cy="log-cancel-button"
                  onClick={cancel}
                >
                  Cancel
                </Button>
              </>
            )}
            {!searching && result && <Summary result={result} />}
            {autoRefresh && !canFollow(filters) && (
              <span>Auto-refresh is paused for this search.</span>
            )}
          </div>

          {!!error && (
            <div role="alert" className={styles.notice}>
              {(error as Error).message}
              <Button
                size="xsmall"
                color="default"
                data-cy="log-retry-button"
                onClick={() => show(filters, page)}
              >
                Retry
              </Button>
            </div>
          )}

          {result && !searching && !query.isPreviousData && (
            <Paging
              result={result}
              page={page}
              onShow={(nextPage) => show(filters, nextPage)}
              onContinue={() => resume.mutate(result)}
            />
          )}

          <LogOutput
            rows={rows}
            selected={selected}
            wrapLines={wrapLines}
            showTimestamps={showTimestamps}
            keyword={result?.params.keyword || ''}
            emptyMessage={emptyMessage(result, searching)}
            onToggle={toggle}
            outputRef={outputRef}
          />
        </div>
      </div>
    </>
  );
}

function emptyMessage(result: LogSearchResult | undefined, searching: boolean) {
  if (searching) {
    return 'Loading…';
  }
  if (!result) {
    return 'No results to show.';
  }
  return result.params.keyword || result.params.since || result.params.until
    ? 'No log line matches these filters.'
    : 'No logs available';
}

function localTime(value: string) {
  return format(new Date(value), 'yyyy-MM-dd HH:mm:ss');
}

function Summary({ result }: { result: LogSearchResult }) {
  const { params, lines, matches, found, scanned, oldest } = result;

  return (
    <span>
      {!params.keyword && `${lines.length} lines`}
      {params.keyword &&
        params.order !== 'oldest' &&
        `${matches} of ${found} matching lines shown, ${scanned} lines searched`}
      {params.keyword &&
        params.order === 'oldest' &&
        `${matches} matching lines shown, ${scanned} lines searched`}
      {oldest && ` · Docker keeps logs from ${localTime(oldest)}`}
    </span>
  );
}

function Paging({
  result,
  page,
  onShow,
  onContinue,
}: {
  result: LogSearchResult;
  page?: LogParams;
  onShow(page?: LogParams): void;
  onContinue(): void;
}) {
  const { params, more, partial, next, matches } = result;
  const kind = params.keyword ? 'matching lines' : 'lines';
  const newest = params.order !== 'oldest';
  // Without a filter Docker returns only the lines asked for, so more may exist.
  const full = !params.keyword && !params.until && matches >= params.limit;
  const older = newest && (more || full) ? olderParams(result) : undefined;
  const later = !newest && more && !partial && next;

  if (!partial && !older && !later && !page) {
    return null;
  }

  return (
    <div className={styles.notice}>
      {partial && next && (
        <>
          <span>
            The search stopped after 20 seconds at {localTime(next)}. Later
            lines were not searched.
          </span>
          <Button
            size="xsmall"
            data-cy="log-continue-button"
            onClick={onContinue}
          >
            Continue search
          </Button>
        </>
      )}
      {older && (
        <>
          {more && <span>Older {kind} exist.</span>}
          <Button
            size="xsmall"
            color="default"
            data-cy="log-older-button"
            onClick={() => onShow(older)}
          >
            Show older lines
          </Button>
        </>
      )}
      {later && (
        <>
          <span>Later {kind} exist.</span>
          <Button
            size="xsmall"
            color="default"
            data-cy="log-next-button"
            onClick={() => onShow({ ...params, since: next })}
          >
            Show next {kind}
          </Button>
        </>
      )}
      {page && (
        <Button
          size="xsmall"
          color="default"
          data-cy="log-first-button"
          onClick={() => onShow()}
        >
          Back to the first results
        </Button>
      )}
    </div>
  );
}

/**
 * Keeps the newest lines in view, until the reader scrolls away from them.
 * Oldest matches are read from the top.
 */
function useStickyScroll(rows: LogRow[], atEnd: boolean, search: unknown[]) {
  const ref = useRef<HTMLPreElement>(null);
  const stick = useRef(true);
  const searchKey = JSON.stringify(search);

  useEffect(() => {
    stick.current = true;
  }, [searchKey]);

  useEffect(() => {
    const element = ref.current;
    if (!element) {
      return undefined;
    }

    function onScroll() {
      stick.current =
        element!.scrollHeight - element!.scrollTop - element!.clientHeight < 40;
    }
    element.addEventListener('scroll', onScroll, { passive: true });
    return () => element.removeEventListener('scroll', onScroll);
  }, []);

  // Runs before the browser reports the scroll position the new lines left
  // behind, which would look like the reader scrolling away.
  useLayoutEffect(() => {
    const element = ref.current;
    if (element && stick.current) {
      element.scrollTop = atEnd ? element.scrollHeight : 0;
    }
  }, [rows, atEnd]);

  return ref;
}
