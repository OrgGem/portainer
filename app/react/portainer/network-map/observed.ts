export type FlowStats = {
  Count: number;
  Bytes: number;
  DurationCount: number;
  AverageMs: number;
  P95Ms: number;
  Http2xx: number;
  Http3xx: number;
  Http4xx: number;
  Http5xx: number;
  LastSeen: number;
};
export type ObservedRoute = FlowStats & {
  ID: string;
  Enabled: boolean;
  TCP: boolean;
  CanaryCount: number;
};
export type Observed = {
  EndpointID: number;
  Revision: number;
  ContainerID: string;
  Window: number;
  From: number;
  SampledAt: number;
  Status:
    | 'ok'
    | 'partial'
    | 'disabled'
    | 'unavailable'
    | 'not_installed'
    | 'not_synced';
  Truncated: boolean;
  Skipped: number;
  Routes: ObservedRoute[];
};
