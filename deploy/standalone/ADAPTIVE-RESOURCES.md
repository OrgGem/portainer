# Bảo vệ tài nguyên Docker host · Phase 15A–15I.4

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
- Mỗi host có một lượt lấy mẫu tại một thời điểm. Sau khi hoàn tất mới đợi tiếp ít nhất 30 giây. Mặc định cần 3 lượt liên tiếp đạt hoặc vượt một ngưỡng để giảm CPU. Ví dụ High → Critical → High đủ điều kiện xử lý ở mức High. Khôi phục tự động cần 3 lượt Normal liên tiếp. Thời gian chờ mặc định sau mỗi lần cập nhật một container là 180 giây. Không tự chỉnh khi mất Agent, sai daemon ID, thiếu CPU/RAM hoặc mẫu quá cũ. Khi áp dụng chính sách, Server khởi động lại sẽ tạm ngừng nhận tải mới cho tới mẫu hợp lệ đầu tiên.
- Mặc định CPU ở 70/85/95% hoặc RAM ở 75/85/92% lần lượt kích hoạt Elevated, High, Critical. RAM dùng `MemTotal - MemAvailable`. Linux có PSI sẽ nâng lên High từ 1% và Critical từ 5% thời gian chờ bộ nhớ toàn hệ thống trong 10 giây. RAM khả dụng chạm sàn MiB đưa host vào Critical. Một lần tăng `oom_kill` có thể đến từ cgroup riêng. Portainer ghi cảnh báo và nâng lên ít nhất Elevated. OOM đi kèm RAM từ ngưỡng High hoặc PSI từ 1% mới đưa host lên Critical do OOM.
- Agent trả cả thời điểm lấy mẫu và thời điểm phản hồi `servedAt`. Server tính tuổi mẫu theo chênh lệch trên cùng đồng hồ Agent và cộng thời gian gọi. Với Agent cũ, Server dùng HTTP `Date` nếu có. Mẫu mới nhận đã cũ hơn 45 giây hoặc trùng mẫu trước không được tính thêm. Khi bận khóa, bộ điều khiển giữ thời điểm mẫu cũ. Sau hai chu kỳ cộng 15 giây, mẫu đó hết hiệu lực để nhận tải mới.

| Priority | CPU shares | Đích CPU khi Elevated / High / Critical, theo % trần | Reservation theo % trần RAM |
| --- | ---: | ---: | ---: |
| Critical | 2048 | 100 / 100 / 100 | 50 |
| High | 1536 | 100 / 100 / 100 | 40 |
| Normal | 1024 | 100 / 100 / 75 | 30 |
| Low | 512 | 100 / 75 / 50 | 20 |
| Background | 256 | 75 / 50 / 25 | 10 |

CPU quota thay đổi từng bước, mặc định 10% trần. Chỉ khôi phục khi tải trở lại Normal. Shares là trọng số tương đối khi tranh chấp CPU. Reservation là ưu tiên bộ nhớ mềm, phần tăng thêm có thể giảm theo mức áp lực, không giảm dưới reservation ban đầu. Mặc định tắt tăng RAM cứng. Khi bật, tăng từng bước chỉ trên container có nhãn cấp phát, có trần RAM hữu hạn thấp hơn mức đã cấp, swap giới hạn bằng RAM, host bình thường, đủ dự phòng và working set đạt ít nhất 80% trần hiện tại sau khi trừ cache file có thể thu hồi. Không tự động thu hẹp trần RAM hay stop/restart container. Thay đổi quota CPU có thể làm tăng độ trễ.

Với container cũ được chọn nhận quản lý, trần mặc định cho container mới không ép giảm CPU đang chạy. Khi tải Normal, Portainer giữ quota hữu hạn đã có, kể cả khi cao hơn đích mới. Khi có áp lực, mỗi lần giảm vẫn theo bước cấu hình. Nếu CPU chưa giới hạn, cần đặt rõ CPU tối đa trong rule trước khi áp quota. Với RAM chưa giới hạn, hãy đặt trần bằng redeploy có kế hoạch. CPU và RAM được xét riêng khi khôi phục. Ví dụ RAM chưa giới hạn của một ứng dụng có thể chặn cấp phát mới nhưng vẫn cho phép worker khác phục hồi CPU đã dành sẵn.

## 15D · Kiểm soát cấp phát

Ngân sách bao gồm nhãn cấp phát của container đang chạy và đã dừng, các container được nhận quản lý và phần tài nguyên BuildKit đang chạy trên daemon. Mỗi builder dùng chung tính một lần. Các lần tạo cùng lượt đo khấu trừ tiếp phần RAM đã cam kết. Khi bật Static/Hybrid, dùng managed Compose builder. Docker build trực tiếp và legacy build bị từ chối vì không xác minh được trần chung. Hybrid trì hoãn build khi High/Critical tối đa 90 giây và từ chối tạo container khi Critical. Thiếu số liệu, không còn ngân sách hoặc chạm sàn RAM có thể khiến thao tác bị từ chối ngay. Compose và GitOps dùng chung bước kiểm tra trước khi tạo workload.

Portainer giữ chỗ cho thao tác tạo và triển khai đang chạy rồi nhả khóa trước thao tác Docker chậm. Lần kiểm tra kế tiếp đối chiếu phần đã xuất hiện trên Docker để tránh tính hai lần. Với luồng thay thế dừng bản cũ trước khi chạy bản mới, chỉ tính thêm RAM vượt mức đã cấp cho đúng replica đang chạy. Replica mới, đã dừng hoặc sai service không được hưởng phần trừ này. Khi vượt ngân sách, Portainer chặn tải mới và chỉ xét thay thế có thể xác nhận không tăng hạn mức hay số replica. Các điều kiện về độ mới của mẫu, mức tải và RAM khả dụng vẫn áp dụng. Nếu nhãn cấp phát sai, kiểm tra tên hoặc ID trong thông báo và tạo lại workload với cấu hình hợp lệ.

Trần áp dụng cho luồng đi qua Portainer Server này. Docker CLI bên ngoài, server khác, tiến trình ngoài Docker và ứng dụng cũ chưa đưa vào quản lý không nằm trong ngân sách. Container hệ thống do Portainer quản lý được loại khỏi điều chỉnh. Giới hạn ổ đĩa tĩnh và xoay log tiếp tục theo [chính sách chung](RUNTIME-LIMITS.md). Không có thao tác tự thu nhỏ volume hay xóa dữ liệu.

## 15E · Theo dõi và hoàn tác

Trong **Resource management** xem mức áp lực, giới hạn hiện tại, đề xuất và 64 sự kiện gần nhất. Đổi sang Observe Only sẽ dừng điều chỉnh và gỡ kiểm tra bổ sung cho các lần tạo sau. Docker giữ nguyên giá trị đã áp dụng. **Rollback** chuyển sang Observe Only và thử khôi phục các giá trị an toàn. Bộ điều khiển kiểm tra Docker trước và sau cập nhật, bỏ qua container đã thay đổi thủ công. Luôn giữ trần RAM đã tăng và giới hạn CPU bảo vệ. Chỉ khôi phục CPU lên mức gốc trong ngân sách khi mẫu còn mới và host bình thường. Docker bỏ qua cập nhật bằng 0 nên giá trị mặc định được biểu diễn bằng 1024 shares và tối thiểu 6 MiB reservation nếu đã thay đổi. Nếu có phần chưa an toàn để khôi phục, Portainer giữ bản ghi và hiển thị trạng thái chờ. Khi host đã hồi phục và còn ngân sách, kiểm tra **History** rồi bấm **Rollback** lần nữa. Observe Only không tự thực hiện phần còn lại.

## 15F · Kiểm thử

- Chạy `go test ./api/docker/adaptive ./api/docker/runtimepolicy ./api/docker/client ./api/docker/resourcemetrics ./api/http/handler/endpoints ./api/http/proxy/factory/docker` và các test Compose trong CI. Chạy `pnpm vitest run app/react/docker/components/ResourceUsage` cho giao diện.
- Fixture mô phỏng 150 container. Bộ điều khiển kiểm tra tối đa 48 workload và cập nhật tối đa 6 mỗi lượt. Nếu có hơn 48 container cũ được chọn nhận quản lý cùng lúc, thu hẹp rule hoặc tạo lại các workload để có nhãn cấp phát.
- Trên host thử nghiệm, so sánh ID, giới hạn CPU/RAM, restart count trước và sau Observe Only. Kiểm tra qua Local và Agent, giao quyền đo lần lượt, xem mẫu sau hơn 30 giây. Chỉ kiểm thử tải Hybrid thực trên host có cgroup phù hợp, tách khỏi production. Theo dõi độ trễ, OOM và tải nền trước khi mở rộng.

## 15G · Vận hành sau nâng cấp

- Trong **Settings → Container resource limits**, kiểm tra giá trị đã lưu ngay cả khi tắt cấp phát chung. Static và Hybrid vẫn dùng các giá trị này cùng phần dự phòng trên host. Mở **Monitoring → Resource management → Manage** để xem trần dự kiến và nguồn cấu hình. Chuyển thử về Inherit trước khi lưu vẫn giữ nội dung đang sửa.
- Trước khi đổi hạn mức, Portainer lưu trạng thái dự kiến, sau đó đọc lại Docker để xác nhận, kể cả khi Docker báo lỗi. Nếu Docker giữ nguyên giá trị cũ, thời gian chờ thử lại tăng theo từng workload, tối đa 10 phút. Nếu chưa đọc được kết quả, bộ điều khiển chờ xác minh ở lần đo kế tiếp hoặc sau khi Server khởi động lại. Nếu giá trị thực tế khác cả hai trạng thái, kiểm tra thay đổi thủ công trước khi tiếp tục.
- Khi Docker báo thiếu khả năng áp quota CPU hoặc giới hạn RAM, chỉ dùng Observe Only hoặc Inherit. Kiểm tra lại cả hai kết nối khi thay Agent. Việc đổi đầu mối lấy mẫu không đặt lại giới hạn đã áp trên Docker.

## 15H · Khôi phục CPU và thay thế workload

- **Original CPU** là giới hạn trước lần điều chỉnh đầu tiên còn lưu. **Recovery ceiling** là trần sau khi áp rule và ngân sách cho workload. CPU thực tế có thể thấp hơn nếu host chưa đủ chỗ. Xem hai giá trị này cùng cột đề xuất trong **Monitoring → Resource management**.
- Khi tải trở về Normal, Portainer giữ nguyên phần đã cấp cho container có nhãn, kể cả container đã dừng, builder đang chạy và lần triển khai đang chờ. Các container nhận quản lý có thể khôi phục từng bước trong phần còn lại, ưu tiên service quan trọng khi tổng trần cũ vượt ngân sách. CPU tạm giảm không trở thành ngân sách cho workload mới.
- **Rollback** giữ trần bảo vệ hữu hạn cho container vốn không giới hạn CPU. Nếu thiếu dữ liệu xác minh trần hoặc chưa đủ khả năng khôi phục, kiểm tra rule, tải host và History trước khi thử lại. Với **Recreate**, Portainer đối chiếu cấu hình Docker với lần điều chỉnh đã xác nhận. Nếu chưa thể khôi phục an toàn, thao tác có thể bị hoãn trước khi dừng container. Thay đổi thủ công không được tự động nâng lên theo nhãn cũ.
- Trong lúc thay thế, chỉ lượt đo ban đầu được trừ phần RAM của replica đang chạy. Lượt đo mới có thể rơi vào khoảng giữa lúc dừng và chạy lại. Portainer giữ đủ chỗ cho bản mới và cả trường hợp cần chạy lại bản cũ khi recreate thất bại, cho đến khi có mẫu sau thao tác.
- Khi vượt ngân sách, service khởi tạo đã thoát cần có dung lượng để chạy lại. Hãy triển khai riêng các service đang chạy hoặc giảm tổng tài nguyên trước. **Inherit** vẫn tuân theo giới hạn chung nếu đã bật trong Settings.
- Nếu nhiều nhãn cấp phát sai, có thể sửa lần lượt bằng **Recreate** dưới chính sách có số liệu hợp lệ. Container cần đang chạy và Docker phải xác nhận được trần CPU, RAM và lớp ghi nếu có quota. Không được tăng các trần này. Hãy kiểm tra dung lượng RAM khả dụng trước, vì nhãn lỗi không được dùng để trừ phần RAM đã đặt.

## 15I · Kiểm tra khi thay container và chuyển đầu mối lấy mẫu

- **15I.1 · RAM dự phòng.** Local và Agent ghi thời điểm lấy mẫu trước khi đọc RAM, rồi ghi thời điểm hoàn tất đo disk riêng. Một lượt quét disk chậm có thể kết thúc sau khi Docker đã chạy lại container. Trong trường hợp đó, Portainer vẫn giữ phần RAM cần cho lần thay thế cho đến khi có số đo RAM mới. Khi bật lại Static hoặc Hybrid, kể cả sau khi khởi động lại Server, Portainer đợi mẫu được lấy sau lúc bật bảo vệ trước khi cho phép cấp phát.
- **15I.2 · Recreate.** Thay đổi RAM hoặc CPU shares không làm mất mức CPU trước khi bị giảm tạm thời. Portainer so sánh `NanoCPUs`, `CPUQuota` và `CPUPeriod` với lần áp dụng đã xác nhận. Thay đổi thủ công các trường này được giữ trong phạm vi trần hiện tại. Nếu cần phục hồi nhưng chưa đủ điều kiện, Portainer từ chối thao tác trước khi dừng container cũ. Chờ host trở lại Normal và kiểm tra lại ngân sách trước khi thử lại.
- **15I.3 · Kiểm thử.** Job **Check resource policy concurrency** chạy trên GitHub Actions khi tạo PR vào nhánh này, đẩy code lên nhánh hoặc đẩy tag phát hành. Có thể chạy lại bằng `CGO_ENABLED=1 go test -race -mod=readonly -p 2 -count=2 -shuffle=on -timeout=5m ./api/docker/adaptive ./api/docker/runtimepolicy ./api/docker/resourcemetrics ./api/docker/client`. Test đọc mẫu Agent và kiểm tra Recreate trước bước dừng container nằm trong job backend.
- **15I.4 · Chuyển Local và Agent.** Khi hai kết nối trỏ đến cùng Docker daemon, dùng **Observe Only** để chuyển đầu mối đo. Kiểm tra cả hai màn hình cho cùng revision và thời điểm mẫu. Đợi lần đo tiếp theo theo chu kỳ đã chọn, tối thiểu 30 giây. Khi Rollback và Recreate cùng xử lý một container, Recreate có thể yêu cầu thử lại sau khi Rollback hoàn tất. Kiểm tra **History** và trạng thái hiện tại trước khi thử lại.
