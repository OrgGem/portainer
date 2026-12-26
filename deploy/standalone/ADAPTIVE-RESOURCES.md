# Bảo vệ tài nguyên Docker host · Phase 15A–15F

**Docker Standalone trên Linux**, kết nối Local hoặc Portainer Agent. Chỉ quản trị viên toàn hệ thống được đổi chính sách. Vào **Environment → Monitoring → Resource management → Manage**. Các trang container và stack có liên kết mở phần cấu hình tương ứng.

## 15A · Cấu hình và phạm vi

| Chế độ | Tạo container và build | Container đang chạy |
| --- | --- | --- |
| Inherit (mặc định) | Dùng [Container resource limits](RUNTIME-LIMITS.md) và [Compose build policy](BUILD-POLICY.md) hiện hành | Không có lượt đo tự động của bộ điều khiển |
| Observe Only | Giữ nguyên chính sách hiện hành | Đo, tính đề xuất, hiển thị cảnh báo và lịch sử. Không gửi Docker Update |
| Static | Áp trần và ngân sách chung, dừng nhận tải mới nếu thiếu số liệu hoặc thiếu RAM dự phòng | Giữ nguyên giới hạn |
| Hybrid | Như Static, thêm kiểm soát theo mức áp lực của host | Điều chỉnh có giới hạn khi đủ mẫu liên tiếp |

1. Chọn **Observe Only** và lưu. Kiểm tra số đo CPU, RAM, thời điểm lấy mẫu, các dòng workload và lý do đề xuất. Cần ít nhất một mẫu hợp lệ từ environment này trước khi bật Static hoặc Hybrid.
2. Chừa tài nguyên cho hệ điều hành, Portainer, Agent, Vector, HAProxy, các tiến trình ngoài Docker và tải đột biến. Mặc định giữ lại 20% CPU và ít nhất giá trị lớn hơn giữa 20% RAM và 1.024 MiB. Có thể đặt mức dự phòng từ 10 đến 90%. Mặc định mỗi container mới dùng tối đa 20% CPU và 10% RAM của host. Trần trong Settings và từng rule chỉ có thể thu hẹp ngân sách.
3. Tạo rule theo tên chính xác. Thứ tự ưu tiên là **Container → Compose service** (project/service) **→ Compose project → Normal**. CPU minimum là sàn cho bước điều chỉnh trong ngân sách, không bảo đảm cấp riêng một số core. Giá trị 0 tại các ô phần trăm của rule dùng giới hạn cấp trên.
4. Tên service và project lấy từ Docker Compose labels. Container cũ thiếu nhãn cấp phát được đánh dấu **Unmanaged**. Muốn thử điều chỉnh, chọn nhận quản lý trực tiếp trên rule và xem lại đề xuất trước khi bật Hybrid. Trên host có nhiều ứng dụng cũ, ưu tiên tạo lại từng stack qua Portainer trong cửa sổ bảo trì để có trần RAM cứng. Không tự đặt trần RAM cho ứng dụng đang chạy không giới hạn.
5. Chọn Static hoặc Hybrid khi có số đo và Docker báo hỗ trợ CPU CFS quota, period và giới hạn memory. Cổng nhận tải mới sẽ đóng cho đến lượt đo tiếp theo sau khi lưu. Không bật ép buộc trên máy Docker không hỗ trợ.

Local và Agent trỏ tới cùng Docker daemon dùng chung một chính sách, ngân sách và bản ghi thay đổi. Environment lưu chính sách là đầu mối đo. Khi chuyển đầu mối, lưu Observe Only ở environment mới và xác nhận đã có dữ liệu. Số revision ngăn hai quản trị viên ghi đè lẫn nhau.

## 15B–15C · Tín hiệu và giới hạn

- Đặt biến môi trường `PORTAINER_METRICS_HOST_ROOT` và mount host chỉ đọc như hướng dẫn Monitoring trên máy chạy Server cho Local hoặc trên từng Agent. Agent dùng API đã xác thực `/host/metrics`. Dữ liệu cgroup và số CPU lấy từ Docker Engine. Máy dùng Docker Desktop báo tài nguyên của Linux VM.
- Mỗi host có một lượt lấy mẫu tại một thời điểm. Sau khi hoàn tất mới đợi tiếp ít nhất 30 giây. Mặc định cần 3 lượt liên tiếp cùng mức áp lực và đợi 180 giây sau mỗi lần cập nhật một container. Không tự chỉnh khi mất Agent, sai daemon ID, thiếu CPU/RAM hoặc mẫu quá cũ. Khi áp dụng chính sách, Server khởi động lại sẽ tạm ngừng nhận tải mới cho tới mẫu hợp lệ đầu tiên.
- Mặc định CPU ở 70/85/95% hoặc RAM ở 75/85/92% lần lượt kích hoạt Elevated, High, Critical. RAM dùng `MemTotal - MemAvailable`. Linux có PSI sẽ nâng lên High từ 1% và Critical từ 5% thời gian chờ bộ nhớ toàn hệ thống trong 10 giây. Số `oom_kill` tăng hoặc RAM khả dụng chạm ngưỡng MiB tối thiểu cũng đưa host vào Critical.

| Priority | CPU shares | Đích CPU khi Elevated / High / Critical, theo % trần | Reservation theo % trần RAM |
| --- | ---: | ---: | ---: |
| Critical | 2048 | 100 / 100 / 100 | 50 |
| High | 1536 | 100 / 100 / 100 | 40 |
| Normal | 1024 | 100 / 100 / 75 | 30 |
| Low | 512 | 100 / 75 / 50 | 20 |
| Background | 256 | 75 / 50 / 25 | 10 |

CPU quota thay đổi từng bước, mặc định 10% trần. Chỉ khôi phục khi tải trở lại Normal. Shares là trọng số tương đối khi tranh chấp CPU. Reservation là ưu tiên bộ nhớ mềm, phần tăng thêm có thể giảm theo mức áp lực, không giảm dưới reservation ban đầu. Mặc định tắt tăng RAM cứng. Khi bật, tăng từng bước chỉ trên container có nhãn cấp phát, có trần RAM hữu hạn thấp hơn mức đã cấp, swap giới hạn bằng RAM, host bình thường, đủ dự phòng và working set đạt ít nhất 80% trần hiện tại sau khi trừ cache file có thể thu hồi. Không tự động thu hẹp trần RAM hay stop/restart container. Thay đổi quota CPU có thể làm tăng độ trễ.

## 15D · Kiểm soát cấp phát

Ngân sách bao gồm nhãn cấp phát của container đang chạy và đã dừng, các container được nhận quản lý và phần tài nguyên BuildKit đang chạy trên daemon. Mỗi builder dùng chung tính một lần. Các lần tạo cùng lượt đo khấu trừ tiếp phần RAM đã cam kết. Khi bật Static/Hybrid, dùng managed Compose builder. Docker build trực tiếp và legacy build bị từ chối vì không xác minh được trần chung. Hybrid trì hoãn build khi High/Critical tối đa 90 giây và từ chối tạo container khi Critical. Thiếu số liệu, không còn ngân sách hoặc chạm sàn RAM có thể khiến thao tác bị từ chối ngay. Compose và GitOps dùng chung bước kiểm tra trước khi tạo workload.

Trần áp dụng cho luồng đi qua Portainer Server này. Docker CLI bên ngoài, server khác, tiến trình ngoài Docker và ứng dụng cũ chưa đưa vào quản lý không nằm trong ngân sách. Container hệ thống do Portainer quản lý được loại khỏi điều chỉnh. Giới hạn ổ đĩa tĩnh và xoay log tiếp tục theo [chính sách chung](RUNTIME-LIMITS.md). Không có thao tác tự thu nhỏ volume hay xóa dữ liệu.

## 15E · Theo dõi và hoàn tác

Trong **Resource management** xem mức áp lực, giới hạn hiện tại, đề xuất và 64 sự kiện gần nhất. Đổi sang Observe Only sẽ dừng điều chỉnh và gỡ kiểm tra bổ sung cho các lần tạo sau. Docker giữ nguyên giá trị đã áp dụng. **Rollback** chuyển sang Observe Only và thử khôi phục các giá trị an toàn. Bộ điều khiển kiểm tra Docker trước và sau cập nhật, bỏ qua container đã thay đổi thủ công. Luôn giữ trần RAM đã tăng và giới hạn CPU bảo vệ. Chỉ khôi phục CPU lên mức gốc trong ngân sách khi mẫu còn mới và host bình thường. Docker bỏ qua cập nhật bằng 0 nên giá trị mặc định được biểu diễn bằng 1024 shares và tối thiểu 6 MiB reservation nếu đã thay đổi. Kiểm tra History để xử lý các bản ghi bị bỏ qua.

## 15F · Kiểm thử

- Chạy `go test ./api/docker/adaptive ./api/docker/runtimepolicy ./api/docker/client ./api/docker/resourcemetrics ./api/http/handler/endpoints ./api/http/proxy/factory/docker` và các test Compose trong CI. Chạy `pnpm vitest run app/react/docker/components/ResourceUsage` cho giao diện.
- Fixture mô phỏng 150 container. Bộ điều khiển kiểm tra tối đa 48 workload và cập nhật tối đa 6 mỗi lượt. Nếu có hơn 48 container cũ được chọn nhận quản lý cùng lúc, thu hẹp rule hoặc tạo lại các workload để có nhãn cấp phát.
- Trên host thử nghiệm, so sánh ID, giới hạn CPU/RAM, restart count trước và sau Observe Only. Kiểm tra qua Local và Agent, giao quyền đo lần lượt, xem mẫu sau hơn 30 giây. Chỉ kiểm thử tải Hybrid thực trên host có cgroup phù hợp, tách khỏi production. Theo dõi độ trễ, OOM và tải nền trước khi mở rộng.
