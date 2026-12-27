# Phase 16 · Thứ tự dừng container khi host thiếu bộ nhớ

**Memory protection** cho phép quản trị viên chọn dịch vụ cần giữ lâu nhất khi RAM khả dụng của host giảm. Tính năng mặc định tắt. Bắt đầu với **Observe Only** và kiểm tra thứ tự trong **Pressure simulator**. Muốn dừng thật, cần bật cả **Hybrid** và **Allow automatic stops in Hybrid**.

Khi nâng cấp, dùng Server và Companion Agent cùng phiên bản hỗ trợ Phase 16. Với kết nối qua Agent, đợi trạng thái **Applied** và đối chiếu revision trước khi cho phép dừng. Nếu mất kết nối, Portainer giữ các giới hạn hiện có và tạm dừng hành động mới.

## Phạm vi và điều kiện nghiệm thu

1. **16.1 – Chính sách theo Docker daemon.** Giữ riêng ưu tiên CPU và quyền dừng khi thiếu RAM. Bổ sung thứ tự giữ, ngưỡng theo MemAvailable, sàn replica và thời gian hồi phục. Kiểm tra quy tắc sai, trùng, xung đột và cấu hình cũ. Mặc định tắt.
2. **16.2 – Đối chiếu Local và Agent.** Dùng chung một đầu mối xử lý và revision cho các environment trỏ cùng Docker daemon. Agent xác thực yêu cầu, nhận đúng nội dung và xác nhận. Không dừng khi sai ID, mất xác nhận hoặc mẫu cũ. Không có bộ dừng chạy độc lập khi Server ngắt kết nối.
3. **16.3 – Chọn ứng viên.** Hiển thị toàn bộ danh sách trên host, kiểm tra lại giới hạn và danh tính. Luôn giữ đường quản trị, Agent và Server. Với Vector chạy riêng, admin chọn đúng container đã đăng ký và thứ hạng độc lập. Duyệt từ cuối lên, giữ sàn từng service. Kiểm tra tình huống hơn 48 ID và thay đổi giữa các lượt.
4. **16.4 – Cách ly và phục hồi.** Lưu ý định trước mọi thay đổi Docker. Xác nhận restart policy, gửi một tín hiệu dừng, kiểm tra kết quả và đợi số đo mới. Chặn start và triển khai tự động trong phạm vi Portainer. Lưu trạng thái qua restart Server, mở cách ly thủ công. Thử mất phản hồi và lỗi lưu.
5. **16.5 – UI và API.** Cho admin xem trước, đổi thứ tự, đăng ký workload, xem tình trạng đồng bộ và mở cách ly. Chỉ bật hành động thực trong Hybrid có xác nhận. Đồng bộ tài liệu API, kiểm tra TypeScript, lint và các ca tương tác.
6. **16.6 – Nghiệm thu cách ly.** Chạy Go, race detector, Agent overlay, kiểm thử Docker thực trong Linux VM riêng, gồm dừng đúng một container, kiểm tra ID và số lần restart các dịch vụ còn lại. Không tạo áp lực RAM trên máy đang phục vụ. Xác nhận môi trường hiện tại giữ Observe Only.

Phạm vi này là thứ tự ưu tiên khi thiếu RAM. Việc phân nhóm cgroup cha cho hệ điều hành, chuyển RAM động và di chuyển các container cũ là các hạng mục độc lập. Always keep chỉ loại khỏi hành động của Portainer. Kernel OOM vẫn có thể dừng tiến trình. Cần dự phòng ở cấp hệ điều hành để bảo vệ đường SSH.

## Cấu hình trên giao diện

Mở environment Docker Standalone Linux, chọn **Monitoring → Resource management → Manage → Memory protection** bằng tài khoản quản trị toàn cục. Nếu chưa có cấu hình, lưu **Observe Only** và đợi số đo đầu tiên. Chọn **Configure memory protection**, thêm container, service Compose hoặc stack, rồi xếp thứ tự cần giữ từ trên xuống. Các nút di chuyển thay đổi thứ tự trong cùng mức. Đổi mức để di chuyển sang nhóm khác.

| Mức giữ | Ví dụ | Hành vi khi MemAvailable giảm |
| --- | --- | --- |
| Always keep | Portainer Agent, Portainer Server, VPN quản trị | Loại khỏi danh sách tự dừng |
| Last resort | Vector chạy riêng | Chỉ xét khi còn tối đa 1.024 MiB |
| Priority | Web API | Chỉ xét khi còn tối đa 2.048 MiB |
| Standard | Worker hoặc batch | Chỉ xét khi còn tối đa 4.096 MiB |

Các số trên là ví dụ cho host 32 GiB. Chọn ngưỡng đủ lớn cho SSH, Docker, OS, Portainer và lượng cấp phát có thể phát sinh giữa hai lần lấy mẫu. Mỗi chu kỳ cách lần hoàn thành trước tối thiểu 30 giây. Không có ngưỡng cố định phù hợp với mọi tốc độ tăng RAM.

**Pressure simulator** cho phép chọn số MiB khả dụng, thử dừng từng replica và xác nhận số đo tiếp theo ngay trên trình duyệt. Thử mất Agent để kiểm tra trạng thái tạm dừng. Thử mất Vector để xem các dịch vụ còn lại tiếp tục được xem xét. Mô phỏng không gửi lệnh Docker. **Export preview** luôn xuất bản xem trước ở chế độ observe.

- Đích container dùng đúng tên, service dùng `project/service`, stack dùng tên project Compose. Không dùng wildcard. Giới hạn 100 quy tắc. Container ngoài danh sách không được tự dừng.
- **Always keep** thắng mọi quy tắc trùng phạm vi. Sau đó ưu tiên khớp theo container, service, stack. Khi cùng khớp một quy tắc, Docker ID tăng dần quyết định thứ tự. Các giới hạn replica vẫn áp dụng đồng thời. Sàn của stack được áp riêng cho từng service.
- Đặt `minRunning` rõ ràng. Giá trị 0 cho phép dừng replica cuối. Một service có sàn 1 cần ít nhất hai replica khỏe trước khi dừng một replica khỏe. Container đang khởi động, không khỏe, bị cách ly và job Compose chạy một lần không được tính vào số replica khỏe.
- Server và Companion Agent của dự án có nhãn `io.portainer.memory.protected=true`. Với dịch vụ quản trị tùy biến, đặt nhãn này khi tạo container hoặc dùng **Always keep** cho đúng đích, đặc biệt với VPN, bastion và proxy truy cập máy chủ. Không tự suy đoán tất cả đường truy cập của quản trị viên.
- Vector đăng ký theo Docker ID độc lập, bắt buộc dùng quy tắc container riêng để cho phép dừng. Dừng Vector có thể gây gián đoạn thu thập log. Portainer không gửi tín hiệu sang Agent kết nối với Vector. Không dùng cấu hình này để dừng riêng tiến trình bên trong container Agent.

## Áp dụng và xử lý sự cố

1. **Observe Only** hiển thị ứng viên và trạng thái, giữ nguyên cấu hình Docker. Theo dõi trên tải đại diện. Đối chiếu tên và ID trước khi cho phép dừng thật. Local và Agent trỏ cùng daemon chia sẻ policy, phiên bản và danh sách cách ly. Environment lưu cấu hình là đầu mối đo. Chuyển đầu mối ở Observe Only trước khi yêu cầu Hybrid.
2. Khi environment qua Agent là đầu mối, Server ký yêu cầu đồng bộ. Agent kiểm tra daemon, phiên bản, nội dung và xác nhận từng lượt với nonce mới. Server lưu policy và nhật ký bền vững. Agent giữ bản xác nhận trong bộ nhớ và nhận lại toàn bộ cấu hình sau khi khởi động. **Pending** chờ lấy mẫu hoặc đồng bộ. **Applied** xác nhận đúng revision. **Rejected** hoặc **Disconnected** tạm dừng hành động tự động. Agent không tự gửi lệnh dừng khi mất Server.
3. Chỉ bật **Hybrid** và quyền dừng riêng sau khi đã kiểm tra môi trường thử. Chế độ Static không được quyền dừng. Xác nhận áp dụng dùng phiên bản và mã kiểm tra danh sách đã xem. Nếu tên, ID, service, trạng thái hoặc vai trò thay đổi trước khi lưu, cần xem lại. Container thay thế cần xác nhận gắn lại. Quyền dừng cũ không chuyển sang Docker ID mới.
4. Khi thiếu RAM, Server xác minh lại tiến trình, số replica, tình trạng deployment và bộ nhớ thực. Ghi ý định cách ly trước khi sửa Docker, đổi restart thành `no`, kiểm tra lại rồi gửi một SIGTERM. Chỉ một ứng viên được xử lý mỗi mẫu. Không tự nâng lên SIGKILL. Nếu chưa xác nhận dừng, trạng thái `pending` hoặc `uncertain` ngăn việc dừng tiếp. Có thể cần kiểm tra restart policy ngay cả khi chưa gửi tín hiệu. Không tự gửi lại lệnh sau khi mất phản hồi.
5. Chỉ cho phép tăng cấp phát lại khi RAM vượt ngưỡng hồi phục ổn định trong thời gian đã chọn và các điều kiện còn lại đều đạt. Ví dụ đặt trên 5.120 MiB trong 60 giây. Thay đổi ngoài Docker có thể làm sai trạng thái. Nếu còn container chạy trong cách ly, tắt tự dừng trước khi xử lý thủ công.
6. **Release** bỏ khóa của Portainer. Thao tác này không start, khôi phục restart policy hoặc bù dữ liệu log bị thiếu. Kiểm tra RAM và cấu hình trước khi khởi động lại từng dịch vụ. Khi đổi về Observe Only hoặc Inherit, các khóa cũ vẫn tồn tại qua lần khởi động Server tiếp theo. Docker CLI và bộ điều phối bên ngoài Portainer có thể tác động trực tiếp đến workload.

## API

Dùng `GET /api/endpoints/{id}/resource-policy` để lấy revision, policy, inventory và trạng thái. Giữ nguyên các thiết lập tài nguyên khác. Ví dụ cấu hình `policy.memoryProtection` để quan sát trên host 32 GiB.

```json
{
  "mode": "observe",
  "thresholdsMiB": {
    "standard": 4096,
    "priority": 2048,
    "lastResort": 1024,
    "recoverAbove": 5120
  },
  "recoveryStableSeconds": 60,
  "keepOrder": [
    { "target": { "scope": "container", "value": "portainer-agent" }, "tier": "locked", "minRunning": 1 },
    { "target": { "scope": "container", "value": "portainer-vector" }, "tier": "lastResort", "minRunning": 0 },
    { "target": { "scope": "service", "value": "shop/api" }, "tier": "priority", "minRunning": 1 },
    { "target": { "scope": "service", "value": "shop/worker" }, "tier": "standard", "minRunning": 0 }
  ]
}
```

Gửi `PUT` cùng endpoint với `revision` và `policy`. Chỉ khi `policy.mode=hybrid` và `policy.memoryProtection.mode=enforce` mới gửi thêm `memoryInventoryToken` từ `memoryProtection.inventoryToken` của lần xem. HTTP 409 yêu cầu kiểm tra xung đột trước khi lưu lại. Để mở cách ly thủ công, chỉ gửi `revision` và `releaseId` là Docker ID đầy đủ. Theo dõi `memoryProtection.sync`, `appliedRevision`, `nextId`, `incident` và `quarantines` để xác minh kết quả.

## Kiểm thử cách ly

Bộ kiểm thử `TestHybridDockerMemoryPriority` yêu cầu `PORTAINER_TEST_HYBRID_IMAGE` trỏ tới Alpine có sẵn trên Docker Linux thử nghiệm hỗ trợ cgroup. Bài kiểm tra giới hạn quyền cập nhật và gửi tín hiệu vào đúng ID tạm do bài test tạo. Số đo RAM thiếu được cung cấp tại đầu đọc. Không cần cấp phát RAM đến mức OOM. Workflow `container-release.yml` kiểm tra kết quả PASS rõ ràng để phát hiện ca bị bỏ qua.

### Thử một trần Docker giả định với service được bảo vệ

`TestHybridDockerProtectedPressure` trong `api/docker/adaptive/memory_pressure_linux_test.go` dùng một ngân sách cố định 256 MiB cho đúng hai container tạm. Mỗi lượt lấy bộ nhớ còn lại bằng 256 MiB trừ tổng mức sử dụng thực do Docker báo cho hai cgroup. Mọi lần kiểm tra lại trước khi dừng đều đọc lại số đo. Chỉ đầu đọc của bài test dùng công thức này. Cấu hình vận hành vẫn dùng MemAvailable của host.

1. Service `exception` được gắn nhãn bảo vệ và có quy tắc Always keep. Worker cùng project thuộc Standard. Cả hai không có mạng, chạy non-root với root filesystem chỉ đọc.
2. Khi còn trên 224 MiB, không có ứng viên. Ghi 48 MiB vào tmpfs 64 MiB của `exception` để đi qua ngưỡng thử nghiệm. Giới hạn thật của container tạo tải là 96 MiB.
3. Observe Only phải chọn worker và giữ nguyên restart policy. Chỉ trong Docker thử nghiệm, Hybrid được phép dừng worker và khóa khởi động lại. Kiểm tra thời điểm khởi động, số lần restart và chính sách restart của `exception`.
4. Xóa file tạo tải, kiểm tra RAM còn lại trên 240 MiB và worker vẫn bị cách ly. Dọn cả hai container khi kết thúc.

Chạy trên daemon Linux thử nghiệm riêng đã có Alpine, hỗ trợ CPU quota và memory cgroup.

```bash
PORTAINER_TEST_HYBRID_IMAGE=alpine:3.20 CGO_ENABLED=0 go test -mod=readonly -count=1 -timeout=10m -v -run '^TestHybridDockerProtectedPressure$' ./api/docker/adaptive
```

Khi daemon dùng cgroup driver `none`, số liệu nhiều container có thể cùng chỉ về cgroup cha. Không cộng dồn các số này để tính RAM Docker. Cấu hình hiển thị trong `docker inspect` cũng chưa chứng minh kernel đã áp giới hạn.

### Kết quả kiểm thử Phase 16

Trong lần kiểm thử trên máy ảo Linux dùng cgroup v2, ngưỡng **Standard** là 224 MiB còn lại trong ngân sách giả định 256 MiB. Các số đo thay đổi theo lần chạy. Tiêu chí nghiệm thu là chọn đúng worker, giữ nguyên `exception` và tránh tự khởi động lại sau khi nhả RAM.

| Bước | RAM còn lại | Kết quả |
| --- | ---: | --- |
| Trước khi tạo tải | 254,60 MiB | Cả hai container chạy, không có ứng viên dừng |
| `exception` cấp phát thêm 48 MiB | 207,04 MiB | Observe Only đề xuất worker và giữ nguyên cả hai container |
| Cho phép dừng trong Hybrid | 206,79 MiB | Worker nhận SIGTERM và được xác nhận đã dừng. `exception` vẫn chạy |
| Nhả RAM | 255,46 MiB | Worker vẫn bị cách ly. Thời điểm khởi động và số lần restart của `exception` không đổi |

Trên Local và Agent cùng trỏ tới một daemon, đã kiểm tra riêng **Observe Only** với hai service tạm. Cả hai kết nối nhận đúng service được bảo vệ. Khi mô phỏng mất Vector, Agent vẫn kết nối. Khi mô phỏng mất Agent, giao diện chặn bước dừng tiếp theo. Quá trình mô phỏng không gửi lệnh thay đổi Docker.
