# Bảo vệ tài nguyên Docker host · Phase 15A–15P.6

Xem [Phase 16 · Thứ tự dừng container khi host thiếu bộ nhớ](MEMORY-PROTECTION.md) để thiết lập thứ tự giữ và cách ly độc lập với ưu tiên CPU.

**Docker Standalone trên Linux**, kết nối Local hoặc Portainer Agent. Chỉ quản trị viên toàn hệ thống được đổi chính sách. Vào **Environment → Monitoring → Resource management → Manage**. Các trang container và stack có liên kết mở phần cấu hình tương ứng.

Xem [Phase 18A · Resource Policies](RESOURCE-POLICIES.md) để cấu hình giới hạn chung cho CI/CD, build và runtime, sau đó đối chiếu chính sách riêng của từng Docker host.

## 15A · Cấu hình và phạm vi

| Chế độ | Tạo container và build | Container đang chạy |
| --- | --- | --- |
| Inherit (mặc định) | Dùng [Container resource limits](RUNTIME-LIMITS.md) và [Compose build policy](BUILD-POLICY.md) hiện hành | Không có lượt đo tự động của bộ điều khiển |
| Observe Only | Giữ nguyên chính sách hiện hành | Đo, tính đề xuất, hiển thị cảnh báo và lịch sử. Không gửi Docker Update |
| Static | Áp trần và ngân sách chung, dừng nhận tải mới nếu thiếu số liệu hoặc thiếu RAM dự phòng | Giữ nguyên giới hạn |
| Hybrid | Như Static, thêm kiểm soát theo mức áp lực của host | Điều chỉnh có giới hạn khi đủ mẫu liên tiếp. Có thể bật riêng quyền dừng khi thiếu RAM |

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

CPU quota thay đổi từng bước, mặc định 10% trần. Chỉ khôi phục khi tải trở lại Normal. Shares là trọng số tương đối khi tranh chấp CPU. Reservation là ưu tiên bộ nhớ mềm, phần tăng thêm có thể giảm theo mức áp lực, không giảm dưới reservation ban đầu. Mặc định tắt tăng RAM cứng. Khi bật, tăng từng bước chỉ trên container có nhãn cấp phát, có trần RAM hữu hạn thấp hơn mức đã cấp, swap giới hạn bằng RAM, host bình thường, đủ dự phòng và working set đạt ít nhất 80% trần hiện tại sau khi trừ cache file có thể thu hồi. Bộ điều chỉnh giới hạn không tự hạ trần RAM. Dừng do thiếu RAM cần bật riêng Memory protection trong Hybrid. Portainer không tự khởi động lại container bị cách ly. Thay đổi quota CPU có thể làm tăng độ trễ.

Với container cũ được chọn nhận quản lý, trần mặc định cho container mới không ép giảm CPU đang chạy. Khi tải Normal, Portainer giữ quota hữu hạn đã có, kể cả khi cao hơn đích mới. Khi có áp lực, mỗi lần giảm vẫn theo bước cấu hình. Nếu CPU chưa giới hạn, cần đặt rõ CPU tối đa trong rule trước khi áp quota. Với RAM chưa giới hạn, hãy đặt trần bằng redeploy có kế hoạch. CPU và RAM được xét riêng khi khôi phục. Ví dụ RAM chưa giới hạn của một ứng dụng có thể chặn cấp phát mới nhưng vẫn cho phép worker khác phục hồi CPU đã dành sẵn.

## 15D · Kiểm soát cấp phát

Ngân sách bao gồm nhãn cấp phát của container đang chạy và đã dừng, các container được nhận quản lý và phần tài nguyên BuildKit đang chạy trên daemon. Mỗi builder dùng chung tính một lần. Các lần tạo cùng lượt đo khấu trừ tiếp phần RAM đã cam kết. Khi bật Static/Hybrid, dùng managed Compose builder. Docker build trực tiếp và legacy build bị từ chối vì không xác minh được trần chung. Hybrid trì hoãn build khi High/Critical tối đa 90 giây và từ chối tạo container khi Critical. Thiếu số liệu, không còn ngân sách hoặc chạm sàn RAM có thể khiến thao tác bị từ chối ngay. Compose và GitOps dùng chung bước kiểm tra trước khi tạo workload.

Portainer giữ chỗ cho thao tác tạo và triển khai đang chạy rồi nhả khóa trước thao tác Docker chậm. Lần kiểm tra kế tiếp đối chiếu phần đã xuất hiện trên Docker để tránh tính hai lần. Với luồng thay thế dừng bản cũ trước khi chạy bản mới, chỉ khấu trừ phần RAM có thể xác minh của đúng replica đang chạy theo mục 15J.2. Replica mới, đã dừng hoặc sai service không được hưởng phần trừ này. Khi vượt ngân sách, Portainer chặn tải mới và chỉ xét thay thế có thể xác nhận không tăng hạn mức hay số replica. Các điều kiện về độ mới của mẫu, mức tải và RAM khả dụng vẫn áp dụng. Nếu nhãn cấp phát sai, kiểm tra tên hoặc ID trong thông báo và tạo lại workload với cấu hình hợp lệ.

Trần áp dụng cho luồng đi qua Portainer Server này. Docker CLI bên ngoài, server khác, tiến trình ngoài Docker và ứng dụng cũ chưa đưa vào quản lý không nằm trong ngân sách. Container hệ thống do Portainer quản lý được loại khỏi điều chỉnh. Giới hạn ổ đĩa tĩnh và xoay log tiếp tục theo [chính sách chung](RUNTIME-LIMITS.md). Không có thao tác tự thu nhỏ volume hay xóa dữ liệu.

## 15E · Theo dõi và hoàn tác

Trong **Resource management** xem mức áp lực, giới hạn hiện tại, đề xuất và 64 sự kiện gần nhất. Đổi sang Observe Only sẽ dừng điều chỉnh và gỡ kiểm tra bổ sung cho các lần tạo sau. Docker giữ nguyên giá trị đã áp dụng. **Rollback** chuyển sang Observe Only và thử khôi phục các giá trị an toàn. Bộ điều khiển kiểm tra Docker trước và sau cập nhật, giữ nguyên những trường người vận hành đã sửa và chỉ hoàn tác quota CPU đã xác minh khi các trường khác thay đổi. Luôn giữ trần RAM đã tăng và giới hạn CPU bảo vệ. Chỉ khôi phục CPU lên mức gốc trong ngân sách khi mẫu còn mới và host bình thường. Docker bỏ qua cập nhật bằng 0 nên giá trị mặc định được biểu diễn bằng 1024 shares và tối thiểu 6 MiB reservation nếu đã thay đổi. Nếu có phần chưa an toàn để khôi phục, Portainer giữ bản ghi và hiển thị trạng thái chờ. Khi host đã hồi phục và còn ngân sách, kiểm tra **History** rồi bấm **Rollback** lần nữa. Observe Only không tự thực hiện phần còn lại.

## 15F · Kiểm thử

- Chạy `go test ./api/docker/adaptive ./api/docker/runtimepolicy ./api/docker/client ./api/docker/resourcemetrics ./api/http/handler/endpoints ./api/http/proxy/factory/docker` và các test Compose trong CI. Chạy `pnpm vitest run app/react/docker/components/ResourceUsage` cho giao diện.
- Fixture mô phỏng 150 container. Mỗi lượt thường kiểm tra tối đa 48 workload và có thể cập nhật tối đa 6. Khi có đúng 48 container cũ được nhận quản lý, bộ điều khiển kiểm tra thêm một workload khác theo vòng luân phiên nếu có. Nếu có hơn 48 container cũ được chọn nhận quản lý cùng lúc, thu hẹp rule hoặc tạo lại các workload để có nhãn cấp phát.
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
- **15I.2 · Recreate.** Thay đổi RAM hoặc CPU shares không làm mất mức CPU trước khi bị giảm tạm thời. Portainer so sánh `NanoCPUs`, `CPUQuota` và `CPUPeriod` với lần áp dụng đã xác nhận. Thay đổi thủ công các trường này được giữ trong phạm vi trần hiện tại. Nếu cần phục hồi nhưng chưa đủ điều kiện, Portainer chỉ tiếp tục khi có thể giữ trần tạm an toàn theo mục 15K.5. Nếu không, thao tác dừng trước khi tắt container cũ. Chờ host trở lại Normal và kiểm tra lại ngân sách trước khi thử lại.
- **15I.3 · Kiểm thử.** Job **Check resource policy concurrency** chạy trên GitHub Actions khi tạo PR vào nhánh này, đẩy code lên nhánh hoặc đẩy tag phát hành. Có thể chạy lại bằng `CGO_ENABLED=1 go test -race -mod=readonly -p 2 -count=2 -shuffle=on -timeout=5m ./api/docker/adaptive ./api/docker/runtimepolicy ./api/docker/resourcemetrics ./api/docker/client`. Test đọc mẫu Agent và kiểm tra Recreate trước bước dừng container nằm trong job backend.
- **15I.4 · Chuyển Local và Agent.** Khi hai kết nối trỏ đến cùng Docker daemon, dùng **Observe Only** để chuyển đầu mối đo. Kiểm tra cả hai màn hình cho cùng revision và thời điểm mẫu. Đợi lần đo tiếp theo theo chu kỳ đã chọn, tối thiểu 30 giây. Khi Rollback và Recreate cùng xử lý một container, Recreate có thể yêu cầu thử lại sau khi Rollback hoàn tất. Kiểm tra **History** và trạng thái hiện tại trước khi thử lại.

## 15J · Bảo vệ host khi chuyển chế độ và thay workload

### 15J.1 · Chờ triển khai hoàn tất

Ở **Observe Only**, Server theo dõi thời gian thực hiện Compose, Recreate, tạo container và cập nhật hạn mức qua Docker proxy theo daemon. Local và Agent cùng daemon dùng chung thông tin này. Khi giới hạn chung tắt, bước theo dõi giữ nguyên cấu hình tài nguyên của workload. Nếu bật Static hoặc Hybrid trong lúc các thao tác chưa có ngân sách đang chạy, Portainer tạm dừng điều chỉnh và cấp phát mới. Sau khi thao tác cuối kết thúc, kể cả thất bại, cần mẫu RAM lấy sau thời điểm đó. Các lượt đã có giữ chỗ hợp lệ tiếp tục được tính vào ngân sách.

Nên chờ dịch vụ khởi động ổn định và hoàn tất mọi lần deploy trước khi đổi chế độ. Trạng thái các thao tác và ngân sách khởi động nằm trong bộ nhớ của Server. Khi khởi động lại, Server chờ mẫu mới nhưng không thể khôi phục tiến độ các thao tác bên ngoài hoặc đã mất kết nối từ lần chạy trước.

### 15J.2 · RAM khi thay thế và khởi động

- Nhãn cấp phát giữ ngân sách tổng. Khi thay replica, phần RAM được khấu trừ tối đa bằng giá trị nhỏ nhất giữa nhãn hoặc ngân sách đã nhận quản lý, trần RAM Docker hiện tại và số byte bộ nhớ ẩn danh đang cư trú trong RAM. File cache có thể thu hồi đã góp vào MemAvailable nên bị loại khỏi phần trừ.
- Portainer dùng Docker Inspect và thống kê một lần cho tối đa 48 replica liên quan, với thời hạn chung 3 giây. Nếu thiếu số liệu hoặc replica vừa khởi động sau mẫu RAM thì cần đủ dung lượng cho phần thay mới chưa xác minh. Khi đã vượt ngân sách, Portainer còn phải xác nhận trần cũ trước khi cho thay thế. Kiểm tra diễn ra trước khi dừng container.
- Trong hai phút sau khi hoàn tất triển khai hoặc tăng trần RAM thủ công, hệ thống giới hạn dung lượng dành cho cấp phát mới theo phần còn lại sau cam kết. Nếu RAM đo được thấp hơn thì lấy số thấp hơn. Một mẫu mới sau khoảng thời gian này mới gỡ trần tạm. Ví dụ, nếu trước khi thay thế còn 2.400 MiB, đã khấu trừ đầy đủ replica cũ và cần dự phòng 2.000 MiB, hệ thống chỉ cho cấp thêm 400 MiB dù lúc khởi động ứng dụng báo trống 3.300 MiB.
- Ứng dụng có thể tăng tải lâu hơn hai phút. Cần tính dự phòng cho bộ nhớ hệ điều hành, ứng dụng chưa quản lý và tải nền. Theo dõi MemAvailable, PSI, OOM và thời gian phản hồi khi thử tải.

### 15J.3 · Điều chỉnh thủ công

Với Static hoặc Hybrid, tăng trần CPU hay RAM của container có nhãn yêu cầu mẫu Normal đủ mới, đúng trần hiện tại và còn dung lượng sau khi trừ dự phòng, các lượt deploy và builder. Khi đang thay chính workload đó, chờ hết lượt triển khai rồi thử lại. Giảm giới hạn, đặt trần CPU hữu hạn đầu tiên hợp lệ và sửa reservation không làm tăng trần cứng vẫn được kiểm tra riêng. Tránh hạ trần RAM dưới mức sử dụng. Các cơ chế này áp dụng cho yêu cầu đi qua Portainer Server này.

### 15J.4 · Phục hồi CPU khi mất phản hồi

Nếu Docker đã áp quota nhưng mất phản hồi, Server so sánh chính xác ba trường CPU với thao tác đang chờ. Nếu người vận hành đã sửa RAM hoặc CPU shares, Server giữ nguyên các chỉnh sửa đó và chờ **Rollback** rõ ràng để phục hồi CPU trong ngân sách. Recreate vẫn đối chiếu quota và điều kiện hiện hành trước khi dừng workload. Kiểm tra **History** và trần Docker thực tế sau khi hoàn tác.

### 15J.5 · Chu kỳ đo và phạm vi kiểm tra

Đổi interval trên cùng đầu mối sẽ tính lần đo kế tiếp từ thời điểm hoàn tất lượt trước với interval mới, tối thiểu 30 giây. Sau khi lưu chính sách, việc nâng CPU khi Rollback cần mẫu Normal theo cấu hình mới. Khi có đúng 48 container được nhận quản lý, một vị trí bổ sung dành cho workload còn lại theo vòng luân phiên. Giới hạn 6 cập nhật trong một lượt được giữ nguyên.

### 15J.6 · Kiểm thử trên Docker Linux biệt lập

CI dùng một container Alpine tạm, giới hạn 0,1 CPU và 64 MiB cộng 2.862 byte để kiểm tra cách kernel làm tròn, tắt mạng và mô phỏng tín hiệu tải trong bộ điều khiển kiểm thử. Kiểm tra thay đổi quota xuống 0,09 CPU rồi Rollback, thời điểm khởi động và số lần restart. Trên cgroup v2 còn đối chiếu trực tiếp cpu.max và memory.max. Trên host thử riêng đã có image Alpine, chạy từ thư mục gốc của repo với Docker CLI và Docker SDK trỏ cùng daemon.

```sh
PORTAINER_TEST_HYBRID_IMAGE=alpine:3.20 go test -mod=readonly -count=1 -timeout=10m -run '^TestHybridDocker(Cgroup|ManagedDrift|Rollback)$' -v ./api/docker/adaptive
```

Bài kiểm tra bỏ qua nếu thiếu biến môi trường hoặc Docker local không hỗ trợ áp trần. CI yêu cầu daemon hỗ trợ. Bài kiểm tra không thay đổi chế độ của Portainer Server đang chạy.

## 15K · Giữ ngân sách qua Recreate và khi thiếu số liệu

### 15K.1 · Kiểm tra trước khi phát hành

Workflow `container-release.yml` chạy kiểm thử Docker cgroup và kiểm thử, build Companion Agent ở hai job độc lập. Bước phát hành cần cả hai job này cùng backend, frontend và kiểm thử race thành công. Bài kiểm thử cgroup dùng daemon riêng trên runner Linux theo mục 15J.6.

### 15K.2 · Giữ CPU cho đường lui khi Recreate

Khi thay trực tiếp một container đã nhận quản lý, Portainer giữ đủ chỗ cho mức lớn hơn giữa trần cần để chạy lại bản cũ và ngân sách bản mới. Trong khi thay thế, bộ điều khiển bỏ qua việc điều chỉnh hai ID liên quan. Khi xóa bản cũ thành công, nhãn của bản mới tiếp quản ngân sách. Nếu thao tác thất bại hoặc chưa xác nhận được việc xóa, hệ thống tiếp tục tính phần dành cho bản cũ cho tới khi có mẫu sau thao tác.

Recreate vẫn có gián đoạn vì Docker phải dừng container cũ. Nếu đổi tên, ngắt mạng hoặc khởi động bản mới thất bại, Portainer thử phục hồi tên, các kết nối đã ngắt và trạng thái chạy ban đầu. Nếu daemon mất kết nối, hãy kiểm tra cả hai ID, mạng và log Server trước khi thử lại.

### 15K.3 · Xác minh trần RAM

Local và Companion Agent trả về kích thước trang nhớ của host. Portainer chỉ chấp nhận số byte Docker đã cấu hình hoặc đúng giá trị làm tròn xuống theo trang nhớ. Với Agent cũ thiếu trường này, hệ thống đối chiếu các kích thước trang Linux 4, 8, 16, 32 và 64 KiB. Việc tính ngưỡng tăng RAM dùng trần có hiệu lực. Nếu không khớp, hệ thống bỏ qua đề xuất tăng và không khấu trừ RAM của replica chưa xác minh khi thay thế.

### 15K.4 · Bảo lưu RAM khi mất mẫu

Trong Static và Hybrid, khi không lấy được số liệu hợp lệ, hệ thống chặn cấp phát mới cần kiểm tra ngân sách. Lần triển khai đã được duyệt và hoàn tất trong thời gian đó vẫn tính vào lần đo hợp lệ gần nhất. Mẫu bị thiếu và mẫu đo được 0 MiB có ý nghĩa khác nhau. Việc chuyển tạm qua Observe Only giữ lại các cam kết trong bộ nhớ của Server.

Ví dụ, nếu cam kết khởi động chỉ còn cho phép cấp 8.000 MiB, mẫu mới báo trống 9.000 MiB vẫn chỉ cho dùng tối đa 8.000 MiB. Cần có mẫu mới sau hai phút để bỏ giới hạn tạm. Nếu chưa từng có mẫu, hệ thống tính cam kết vào mẫu hợp lệ đầu tiên. Khởi động lại Server hoặc chuyển sang Inherit sẽ mất thông tin tạm này. Nên đợi các dịch vụ khởi động ổn định và kiểm tra số liệu mới trước khi bật lại giới hạn.

### 15K.5 · Phục hồi CPU khi tổng trần vượt ngân sách

- Trong **Resource management**, cảnh báo **Adopted containers with unlimited CPU** liên kết tới từng container cần đặt trần. Trong Hybrid, lúc tải Normal, hệ thống ưu tiên áp dụng trần CPU đã khai báo rõ ràng cho các container đó. Các container nhận quản lý khác phải đợi mẫu xác nhận trần hữu hạn để được tăng CPU.
- Với **Recreate** trực tiếp, nếu tải Normal nhưng tổng trần đã vượt ngân sách, Portainer có thể khởi động bản thay thế ở mức CPU tạm đã xác minh hoặc thấp hơn nếu quy tắc mới chặt hơn. Ví dụ, trần phục hồi là 0,8 CPU và mức đang dùng là 0,5 CPU thì bản mới khởi động ở 0,5 CPU. Mức phục hồi được lưu theo ID mới trước khi chạy. Việc tăng sau đó còn phụ thuộc vào ngân sách, thời gian chờ và chính sách.
- Nếu không xác minh được cấu hình hoặc không đủ RAM, yêu cầu bị từ chối trước khi dừng container. Khi chuyển trạng thái giữa lúc Recreate hoặc lưu mức phục hồi thất bại, hệ thống thử đưa bản cũ trở lại. Không tự động sao chép các thay đổi RAM hay CPU shares cũ vào bản ghi phục hồi CPU mới.

### 15K.6 · Kiểm tra trên host thử nghiệm

Mở **Monitoring → Resource management** ở Local và Agent. Nếu cùng daemon, xác nhận chế độ **Observe Only**, cùng revision, cùng thời điểm đo và có mẫu tiếp theo sau ít nhất 30 giây. So sánh ID, thời điểm khởi chạy, số lần restart, quota CPU và giới hạn RAM của ứng dụng trước và sau khi cập nhật Server và Agent.

Giữ Observe Only nếu Docker báo không hỗ trợ giới hạn CPU hoặc RAM. Trước khi bật Hybrid trên host khác, thử mục 15J.6 trên daemon biệt lập có cgroup hoạt động, theo dõi độ trễ và mức dùng RAM trong một chu kỳ tải đại diện. Bài kiểm thử mô phỏng áp lực chỉ xác minh đường điều chỉnh và hoàn tác trên Docker, không đánh giá được độ trễ thực tế của ứng dụng.

## 15L · Xác minh Recreate và giữ dung lượng để khôi phục

### 15L.1 · Nhận diện container sau khi đổi tên

Với Static và Hybrid, trước khi dừng container, Server lưu ID gốc, tên, trạng thái chạy và thông tin nhận quản lý. Trước khi chạy bản thay thế, Server lưu cả ID mới. Nếu không ghi được thông tin cần thiết, thao tác dừng tại bước kiểm tra đó. Khi Portainer khởi động lại, bộ điều khiển đối chiếu bản ghi với danh sách Docker mới, kể cả các container đã dừng. Container cũ mang hậu tố `-old` vẫn cần được đối soát, ngay cả khi quy tắc chỉ khớp với tên gốc.

### 15L.2 · Mất phản hồi từ Docker

Sau khi mất phản hồi Start, Server kiểm tra hai ID. Nếu bản mới đã chạy và bản gốc đã dừng, Server giữ bản mới. Chỉ chạy lại bản gốc sau khi xác minh an toàn và loại bỏ bản thay thế đã tạo. Các bước dọn dẹp dùng thời hạn riêng và không ép xóa container đang chạy.

Khi thấy **Recreate recovery pending** trong **Monitoring → Resource management**, kiểm tra cả hai ID, trạng thái, tên, kết nối mạng và quy tắc nhận quản lý. Nếu giữ bản gốc, hãy khôi phục tên, quy tắc và trạng thái chạy ban đầu, đồng thời kiểm tra rằng bản thay thế không còn. Nếu giữ bản mới, xác minh dịch vụ và dữ liệu trước khi dọn bản gốc đã dừng. Với thao tác chưa xác minh, chờ lần đối chiếu Docker mới theo 15M.3. Trong khi chưa xác định được kết quả, Static và Hybrid tạm giữ cấp phát cần kiểm tra và dừng tự điều chỉnh. Vòng giám sát không tự khởi động hay xóa container để giải quyết xung đột.

### 15L.3 · Dự phòng RAM để quay lại bản cũ

Recreate tính cả khả năng phải chạy lại bản gốc. Khi biết trần RAM hữu hạn của bản đang chạy, phải có đủ RAM cho phương án tốn nhiều hơn giữa bản mới và việc phục hồi bản gốc. Khi chưa rõ kết quả, hệ thống giữ phần dự phòng tương ứng trong thời gian khởi động, kể cả khi bản mới yêu cầu ít RAM hơn. Trần tạm trong bộ nhớ vẫn có giới hạn nêu ở 15K.4. Với bản gốc chưa có trần RAM, không thể dự phòng toàn bộ mức đỉnh chưa biết. Nên đặt trần trong cửa sổ bảo trì và quan sát một chu kỳ tải trước khi tự động hóa.

### 15L.4 · Đọc lại RAM trên Local và Agent

Nếu dùng RAM có thể giải phóng từ container cũ để duyệt Recreate hoặc Compose, Server đọc lại MemAvailable sau khi lấy thống kê Docker. Số đọc thấp hơn giới hạn cả các lượt cấp phát cạnh tranh. Ví dụ, khi RAM trống giảm từ 2.750 xuống 2.050 MiB, dự phòng là 2.000 MiB và cần tăng thêm 200 MiB, Portainer từ chối thay thế trước khi dừng dịch vụ.

Nâng Companion Agent cùng phiên bản với Server hoặc nâng Agent trước. Kiểm tra mount chỉ đọc cho số liệu host. Nếu Agent cũ, mất kết nối hoặc không thể xác nhận số đo mới, thao tác cần khấu trừ RAM sẽ bị từ chối. Lần đọc này chỉ lấy RAM, không quét đĩa và không đổi chu kỳ dashboard tối thiểu 30 giây.

### 15L.5 · Thay đổi chính sách trong lúc triển khai

Server kiểm tra lại phiên bản chính sách, độ mới của mẫu và tình trạng host trước Stop và Start. Khi chuyển thông tin phục hồi CPU sang ID mới, cả hai ID phải thuộc cùng lượt triển khai đã được duyệt. Quota CFS được quy đổi với chu kỳ mặc định 100.000 µs khi Docker không ghi rõ và được làm tròn lên khi tính phần dự phòng. Nếu lưu Static hoặc Hybrid gặp HTTP 409 trong bước Start, đợi Recreate kết thúc, tải lại chính sách rồi lưu lại. Có thể chuyển về Observe Only để ngừng tự điều chỉnh.

### 15L.6 · Kiểm thử và triển khai thử

Lệnh ở 15J.6 chạy hai bài trên daemon Docker Linux biệt lập có image Alpine đã gắn tag. Bài CPU thay đổi quota và hoàn tác trên cùng container, kiểm tra không có restart. Bài Recreate chủ động dùng tag không tồn tại để bước Create thất bại, sau đó kiểm tra ID, tên, mạng, CPU, RAM và phần RAM dự phòng của bản được phục hồi. Chỉ chạy trên host thử. Bài Recreate có dừng và chạy lại container tạm.

Trên host cần review, giữ **Observe Only**, xác minh cùng daemon qua Local và Agent theo 15K.6. Chỉ cân nhắc Hybrid sau khi Docker hỗ trợ các trần cần thiết, số liệu ổn định, còn đủ dung lượng đĩa và đã kiểm tra độ trễ trên tải thực. Observe Only không áp thêm giới hạn của chính sách thích ứng và vẫn tôn trọng cấu hình giới hạn chung của Portainer.

## 15M · Khôi phục dịch vụ và xác nhận kết quả Recreate

### 15M.1 · Khi Stop trả về muộn

Docker có thể tiếp tục dừng container sau khi proxy hoặc Agent hết thời gian chờ. Nếu kết quả Stop chưa rõ, Portainer theo dõi đúng ID cũ trong tối đa 25 giây, trong thời hạn khôi phục riêng 30 giây. Portainer không gửi lại Stop. Nếu Docker xác nhận tiến trình cũ đã dừng, Portainer có thể khởi động lại bản gốc sau các bước kiểm tra an toàn. Nếu hết thời gian hoặc mất kết nối, kiểm tra **Recreate recovery pending** và trạng thái Docker trước khi thao tác. Một lần thấy tiến trình cũ vẫn chạy chưa đủ xác nhận Stop đã kết thúc. Trong Static và Hybrid, Server ghi nhận tiến trình trước khi gửi Stop để vẫn kiểm tra được sau khi Server khởi động lại. Nếu bị gián đoạn ngay trước khi gửi Stop, cần xác minh thủ công trước khi khởi động lại dịch vụ trong cửa sổ bảo trì.

### 15M.2 · Mất phản hồi Create hoặc mất kết nối mạng

Mỗi lần tạo bản thay thế có một giá trị riêng cho nhãn `io.portainer.recreate.id`. Khi mất phản hồi Create, Portainer chỉ dọn bản vừa tạo nếu đối chiếu được nhãn, tên, ID và trạng thái. Portainer không ép xóa container đang chạy hoặc xóa theo tên đơn thuần. Nếu có thể đang tồn tại hai bản, kiểm tra cả hai trước khi quyết định bản nào phục vụ lưu lượng.

Portainer thử khôi phục tên và các mạng gốc, đọc lại thông tin sau khi nối mạng. Khi đã xác nhận đúng bản gốc và loại trừ khả năng chạy song song, Portainer có thể khởi động lại tiến trình ngay cả khi một mạng chưa nối được. Cảnh báo vẫn còn cho đến khi các mạng gốc khớp cả tên và ID. Hãy kiểm tra health check, kết nối tới các dịch vụ phụ thuộc và lưu lượng thực. Recreate có thể gây gián đoạn.

### 15M.3 · Xác nhận khôi phục và giữ ngân sách

Khi đã xác nhận khôi phục hoặc chuyển sang bản mới, Server đóng đúng bản ghi của lần thao tác đó ngay khi kết thúc. Việc dừng container sau đó không mở lại bản ghi cũ. Phần dự phòng cho khởi động vẫn tuân theo 15K và 15L. Bản ghi của thao tác chưa rõ kết quả trong Static và Hybrid được giữ qua lần khởi động lại Server. Dự phòng khởi động tạm thời vẫn nằm trong bộ nhớ.

Nếu chỉ còn việc dọn bản cũ đã dừng, một lần đối chiếu mới có thể thu hẹp tạm dừng cấp phát xuống hai ID liên quan. Điều kiện gồm đúng tên, ID, trạng thái và cả hai bản có nhãn phân bổ CPU, RAM hữu hạn phù hợp với trần thực tế. Ngân sách host vẫn tính cả hai. Khi thiếu bằng chứng, Static và Hybrid tạm dừng cấp phát trên host. Vòng giám sát chỉ đối chiếu trạng thái và liên kết trong Portainer. Người vận hành xác nhận bản phục vụ và dữ liệu trước khi tự dọn bản cũ.

### 15M.4 · Rollback và Observe Only

Rollback dùng thời điểm bắt đầu đọc danh sách Docker để kiểm tra kết quả Recreate. Việc tăng CPU vẫn cần mẫu tải đủ mới và ngân sách cho phép. Nếu thấy **Rollback incomplete**, xem **History**, xử lý nguyên nhân rồi thử Rollback lại. Trong **Observe Only**, Server cũng đối chiếu các bản ghi tạm khi giới hạn chung của Portainer đang bật. Bản ghi tạm không tồn tại qua lần khởi động lại Server. Observe Only không bật điều chỉnh tài nguyên tự động.

### 15M.5 · Quyền truy cập, webhook và trạng thái trên UI

Khi xác nhận bản mới đã chạy và bản gốc đã dừng hoặc được dọn, Portainer chuyển liên kết quyền truy cập và webhook của môi trường trong một giao dịch. Thao tác có thể lặp lại sau mất phản hồi. Nếu lần đọc chi tiết cuối cùng lỗi, API có thể trả HTTP 500 dù container đã chạy. Tải lại danh sách, đối chiếu ID và kiểm tra webhook trước khi thử lại.

Mở **Monitoring → Resource management → Manage**. Khi có sự cố, **Pending recoveries** hiển thị nguyên nhân, liên kết tới các ID đã biết và phạm vi ảnh hưởng. **Host-wide** báo tạm dừng cấp phát mới trên host. **This workload only** chỉ ra thao tác cần kiểm tra riêng. API `GET /api/endpoints/{id}/resource-policy` trả `recoveries[]` với `name`, `originalId`, `replacementId` nếu có, `reason`, `blocksAdmissions`. Trường `rollbackPending` báo một lần hoàn tác chưa xong. `canRollback` cho biết còn thay đổi có thể hoàn tác.

### 15M.6 · Kiểm thử trước khi bật Hybrid

Chạy các ca Docker thật trên máy thử cách ly có CPU và memory controller. Docker CLI và SDK cần cùng trỏ tới Docker daemon thử nghiệm, với image Alpine có sẵn. Ca Stop mô phỏng proxy hết hạn sau 3 giây và tiến trình cần 16 giây để dừng. Hai ca còn lại kiểm tra quota, số lần khởi động và Rollback trên cgroup.

```sh
PORTAINER_TEST_HYBRID_IMAGE=alpine:3.20 go test -mod=readonly -p 1 -count=1 -timeout=10m -run '^Test(RecreateDockerDelayedStop|HybridDocker(Cgroup|ManagedDrift|Rollback))$' -v ./api/docker ./api/docker/adaptive
```

Trên host đang phục vụ, giữ **Observe Only**. Với Local và Agent cùng daemon, đối chiếu revision, đầu mối đo và thời điểm lấy mẫu sau ít nhất một chu kỳ. Kiểm tra CPU, RAM, dung lượng đĩa và các cảnh báo đang chờ trên cả hai màn hình. Không bật Hybrid khi Docker thiếu khả năng áp trần hoặc chưa xác minh được các lần khôi phục.

## 15N · Giảm gián đoạn khi Recreate và giữ trần tài nguyên host

### 15N.1 · Kiểm tra lại ngay trước Stop (R13)

Recreate có thể mất thời gian pull image hoặc chờ cấp phát. Portainer giữ riêng dữ liệu ban đầu, ghi ý định dừng khi có nhật ký chính sách rồi đọc lại đúng ID Docker. Nếu tên, tiến trình, trạng thái, mạng, nhãn hoặc cấu hình tài nguyên đã thay đổi, thao tác kết thúc trước Stop. Hãy làm mới thông tin container và xem nguyên nhân trước khi thử lại. Container tự xóa khi dừng (`--rm`) bị từ chối vì không còn bản gốc để phục hồi.

Nếu lần kiểm tra cuối cho thấy container đang khởi động lại liên tục, hãy dùng **Stop** khi có thể gián đoạn dịch vụ. Nếu container đang tạm dừng, hãy dùng **Resume**. Khi Docker báo `dead`, kiểm tra lỗi dọn dẹp trên Docker daemon. Sau khi xử lý, làm mới thông tin rồi mới thử Recreate. Nếu không xác minh được ID hoặc trạng thái, Portainer không gửi Stop.

Docker xử lý Inspect và Stop thành hai lệnh riêng. Khi Stop thành công, Portainer kiểm tra lại ID, tên, trần tài nguyên và trạng thái đã dừng trước khi đổi tên. Nếu tiến trình vừa khởi động lại trong khoảng giữa hai lệnh, mốc tiến trình đã dừng được dùng khi khôi phục. Với cấp phát đang được kiểm soát, Portainer còn xác minh ID, tên, mã thao tác và giới hạn CPU/RAM thực tế của bản mới trước Start.

### 15N.2 · Khi Docker còn giữ tên (R14)

Nếu mất phản hồi Create, Portainer tra cứu tên rồi đối chiếu ID và mã thao tác. Chỉ dọn bản tạo dở được xác minh, không ép xóa container đang chạy. Khi tên tạm thời chưa dùng được, Portainer thử đổi tên lại tối đa 5 lần trong 8 giây, kiểm tra lại quyền sở hữu tên giữa các lần. Khi không nhận được ID từ Create và Docker báo xung đột tên, Portainer ước tính độ trễ từ các lần đọc trước để dành thời gian kiểm tra tên, dọn đúng bản tạo dở và thử Rename. Bước đọc xác nhận kết quả có thể dùng phần thời gian khôi phục còn lại sau cửa sổ đổi tên. Nếu tên thuộc container khác hoặc không xác nhận được mạng, hệ thống giữ trạng thái chờ. Không tự chạy bản gốc dưới tên tạm `-old`. Kiểm tra cả hai ID trước khi xử lý xung đột bằng tay.

### 15N.3 · Stop bị từ chối và Stop chưa rõ kết quả (R15, R16)

Nếu chưa gửi Stop hoặc Docker từ chối rõ ràng, Portainer kết thúc thao tác mà không tự Start. Một lần thoát độc lập về sau không tạo yêu cầu khôi phục giả. Với mất kết nối, lỗi máy chủ hay proxy hết hạn, Docker có thể vẫn đang dừng container. Portainer dành tối đa 25 giây để xác minh trong tổng thời gian khôi phục 30 giây. Hết thời gian vẫn chưa rõ kết quả thì giữ cảnh báo **Stop unconfirmed**.

Trong nhật ký chính sách, `StoppingSince` là thời điểm bắt đầu tiến trình cũ. Khi xác minh một lần khởi động lại, `StartedAt` phải mới hơn cả mốc cũ nếu có và mốc ghi nhận kết quả chưa rõ. Cần đối chiếu cả trạng thái, tên, ID và mạng. Chỉ thấy tiến trình vẫn chạy hoặc đã chờ đủ lâu chưa chứng minh Stop kết thúc. Giữ đồng hồ Server và host Docker đồng bộ.

### 15N.4 · Giữ ngân sách theo workload

- **This workload only** giữ nguyên toàn bộ phần CPU và RAM đã cấp, kể cả khi container đang dừng hoặc khởi động lại liên tục. Nếu hai ID cùng tồn tại, bản cũ phải dừng đúng tên tạm và bản mới phải chạy đúng tên. Tính cả hai phần cấp phát. Không tự điều chỉnh những ID này.
- **Host-wide** chặn cấp phát khi thiếu bằng chứng. Ví dụ gồm ID hoặc trạng thái không khớp, chưa xác minh mạng gốc, thiếu nhãn cấp phát cố định, trần CPU/RAM bằng 0 hoặc vượt phần đã cấp. Quy tắc Adopt đơn thuần không chứng minh được một trần cố định.
- Trước khi cho workload khác tăng CPU, hệ thống xét mẫu tải mới, dung lượng dự phòng, RAM đang giữ và phần RAM vừa cam kết chưa phản ánh trong mẫu đo. Khoản cam kết này được tính cả khi rollback vừa chuyển sang Observe Only.

### 15N.5 · Rollback từng phần và chuyển liên kết (R9, R12)

Rollback chuyển chính sách về Observe Only trước. Các workload khác có thể phục hồi CPU trong ngân sách khi đủ bằng chứng. Nếu còn thay đổi chưa hoàn tất, kiểm tra **Rollback incomplete**, chờ mẫu mới, xử lý nguyên nhân rồi thử Rollback lại. Cờ khôi phục Recreate và kết quả Rollback là hai trạng thái riêng.

Nếu Start đã thành công và bản cũ được xác nhận đã dừng nhưng chưa xóa được, Portainer ghi nhận việc dọn dẹp còn chờ ngay cả khi lần Inspect cuối của bản mới gặp lỗi tạm thời. Hệ thống vẫn chặn cấp phát toàn host cho đến khi một lượt đọc mới xác minh được cả hai ID, tên, trạng thái và trần tài nguyên. Phản hồi 404 hoặc ID không khớp không được xem là bằng chứng chuyển giao thành công.

Khi Start đã được xác nhận nhưng chưa chuyển xong quyền truy cập hoặc webhook, Portainer đối chiếu cặp ID ở lần đọc Docker tiếp theo. Bản cũ có thể đã mất hoặc còn dừng đúng tên tạm. Nếu cả hai đang chạy hoặc chưa rõ bản mới, hệ thống giữ nguyên liên kết. Chuyển liên kết không tự xóa bản cũ. Nếu không có nhật ký chính sách, Server lưu riêng tối đa 128 yêu cầu, xử lý luân phiên tối đa 3 yêu cầu mỗi lượt và nghỉ 30 giây sau lượt còn việc. Luồng này chỉ đọc Docker và cập nhật dữ liệu Portainer, có thể tiếp tục sau khi Server khởi động lại.

### 15N.6 · Kiểm tra trên Local và Agent

Mở **Monitoring → Resource management**. Đối chiếu **Pending recoveries**, phạm vi chặn, hai ID, trạng thái Stop và chuyển liên kết. API có thêm hai trường tùy chọn `stopPending` và `handoffPending` trên bản ghi phục hồi. Nếu Local và Agent cùng trỏ tới một Docker daemon, cần đối chiếu cùng revision và đầu mối đo sau ít nhất một chu kỳ. **Observe Only** không tự áp giới hạn. Người vận hành bấm Recreate vẫn có thể làm dịch vụ gián đoạn.

Chỉ chạy nhóm kiểm thử Docker dưới đây trên daemon Linux cách ly có cgroup v2 và image thử đã tải sẵn. Các ca này dừng, khởi động lại và điều chỉnh CPU của container thử. CI kiểm tra cả trường hợp khởi động lại xen giữa hai lượt Inspect.

```sh
PORTAINER_TEST_HYBRID_IMAGE=alpine:3.20 go test -mod=readonly -p 1 -count=1 -timeout=10m -run '^Test(RecreateDocker(DelayedStop|RestartBeforeStop|NetworkHandoff)|HybridDocker(Cgroup|ManagedDrift|Rollback))$' -v ./api/docker ./api/docker/adaptive
```

## 15O · Điều kiện mở lại cấp phát

### 15O.1 và 15O.2 · Xác nhận sau Recreate

Khi chỉ còn bản mới, Portainer kiểm tra đúng ID, tên, trạng thái và nhãn cấp phát, sau đó đối chiếu với trần CPU và RAM mà Docker trả về. Bản gốc có nhãn cũng được kiểm tra khi khôi phục. Trần phải hữu hạn và không vượt phần đã đăng ký. Bản gốc không có nhãn vẫn tuân theo quy tắc khôi phục và Adopt hiện có.

Trong cùng kỳ lấy mẫu, hai lần Inspect của container đang chạy phải thống nhất về tiến trình, trạng thái, nhãn và giới hạn. Nếu kết quả mâu thuẫn, Portainer giữ nhật ký khôi phục. Static và Hybrid tạm chặn cấp phát mới trên host. Không cần xóa nhật ký thủ công hoặc bấm Recreate nhiều lần.

Khi **This workload only** đang hiển thị, Portainer vẫn tính đủ ngân sách của các ID đang được giữ. Bước cấp phát đối chiếu các ID này với danh sách Docker vừa lấy. Nếu container đã đổi tên, thay đổi trạng thái, mất nhãn hoặc biến mất, chờ mẫu hợp lệ tiếp theo. Kiểm tra này dùng lại danh sách có sẵn. Việc kiểm tra không thay đổi chu kỳ giám sát.

### 15O.3 · Compose và GitOps khi host vượt ngân sách

Khi thay thế service, Portainer kiểm tra từng replica đang chạy, kể cả khi giảm số lượng replica. Trần CPU và RAM mới phải nằm trong phần cấp phát và không được tăng so với mức đang áp dụng. Ví dụ, nếu một replica có nhãn 0,8 CPU nhưng Hybrid đã giảm xuống 0,2 CPU, redeploy với 0,8 CPU sẽ bị từ chối trước khi dừng service. Có thể giữ mức 0,2 CPU hoặc giải phóng đủ ngân sách rồi thử lại.

- Portainer so sánh trực tiếp tỷ lệ CPU quota/period, kể cả khi cấu hình mới dùng `cpus`. Việc xác minh dùng chung giới hạn 48 lượt đọc replica trong 3 giây với bước kiểm tra RAM.
- Nếu nhãn cấp phát lỗi khi đang áp chính sách, kiểm tra container được báo lỗi. Dùng Recreate riêng với các trần đã xác minh để sửa. Nếu thiếu bằng chứng, giữ nguyên service đang chạy và kiểm tra lại quyền truy cập Docker, kết nối Agent và tài nguyên host.

### 15O.4 và 15O.5 · Khôi phục tên và mạng

Giới hạn tối đa 5 lần đổi tên trong 8 giây vẫn áp dụng. Với phản hồi Create bị mất, Portainer có thể bỏ qua một lượt thử sớm để dành thời gian cho bản tạo dở xuất hiện. Đọc lại theo ID sau Rename vẫn nằm trong tổng thời hạn khôi phục 30 giây. Nếu thời gian không đủ, hệ thống báo **Recreate recovery pending**. Không tự Start dưới tên tạm.

Trước Stop, Portainer cần xác định được tên và ID của từng mạng gốc. Trước khi tự Start lại bản cũ, Portainer xác minh mọi mạng gốc đã kết nối đúng ID. Nếu thiếu mạng hoặc mạng cùng tên đã được tạo lại với ID khác, kiểm tra cả hai container và khôi phục kết nối phù hợp trước khi can thiệp. Sau Start, kiểm tra health check và đường truy cập của ứng dụng. Trạng thái running chỉ xác nhận tiến trình đang chạy.

### 15O.6 · Kiểm thử và triển khai an toàn

1. Giữ **Observe Only** khi nâng cấp Server và Companion Agent. Ở **Monitoring → Resource management**, đối chiếu Local và Agent trỏ cùng daemon. Kiểm tra revision, đầu mối đo, mẫu mới sau ít nhất 30 giây và **Pending recoveries**.
2. Trên daemon Linux thử nghiệm cách ly, chạy lệnh ở 15N.6. Ca cgroup giảm CPU thật, kiểm tra Compose từ chối tăng lại khi vượt ngân sách và xác minh rollback. Từ 15P, CI yêu cầu cả sáu ca Docker hoàn thành.
3. Khi Docker không hỗ trợ CPU quota hoặc giới hạn RAM, tiếp tục Observe Only. Trước khi thử Hybrid trên host khác, kiểm tra dung lượng đĩa, RAM dự phòng, trần thực của workload và tình trạng truy cập ứng dụng. Không nâng chế độ khi còn khôi phục chưa xác minh.

## 15P · Xác minh giới hạn và chuyển giao container

### 15P.1 và 15P.2 · Kiểm tra trước khi cấp thêm tài nguyên

Khi bật **Static** hoặc **Hybrid**, đổi chính sách, đổi đầu mối đo hoặc khởi động lại Server, Portainer cần kiểm tra từng ID có nhãn cấp phát, kể cả container đang dừng. Mỗi lượt đối chiếu giới hạn CPU và RAM từ Docker Inspect với phần đã dành theo nhãn. Với 144 container có nhãn, danh sách ổn định và không có workload nhận quản lý thêm, cần ba lượt, mỗi lượt 48 ID. Trong lúc chờ, **Monitoring → Resource management** hiển thị số ID còn lại. Đầu mối Local và Agent dùng chung trạng thái của daemon.

Nếu CPU hoặc RAM không giới hạn, cao hơn nhãn, hoặc Docker không xác nhận được giới hạn, Server giữ chặn cấp phát mới và tăng trần kể cả khi ID chưa đến lượt kiểm tra lại. Có thể giảm trần theo các điều kiện an toàn hiện có. Portainer không tự hạ trần RAM đang sử dụng để sửa sai lệch. Kiểm tra tải thực của dịch vụ trước khi chỉnh giới hạn hoặc tạo lại container. Chỉ gỡ cảnh báo khi xác minh được ID đã hợp lệ hoặc danh sách đầy đủ của Docker xác nhận ID đã biến mất.

**Observe Only** chỉ hiển thị cảnh báo. Không có điều chỉnh tự động hoặc hạn chế cấp phát bổ sung. Nếu rollback còn chờ kiểm tra, hãy đợi đủ lượt rồi thử lại trên cùng đầu mối. Những thay đổi qua Docker CLI hoặc hệ thống khác có thể xuất hiện giữa hai lượt kiểm tra. Thời gian phát hiện phụ thuộc vào chu kỳ và kích thước danh sách.

### 15P.3 · Xác nhận phục hồi

Portainer kiểm tra lại tiến trình, nhãn, giới hạn và các mạng cần khôi phục khi chuẩn bị ghi và sau khi ghi. Khi dữ liệu mâu thuẫn hoặc mất phản hồi xác minh, Server giữ bản ghi phục hồi, dừng các điều chỉnh tiếp theo trong lượt đó và chờ kiểm tra lại. Chỉ xóa bản ghi đang chờ sau khi đã lưu thành công kết quả xác minh. Nếu kết quả kiểm tra cấp phát thay đổi trong lúc Recreate, Portainer kiểm tra lại điều kiện trước Stop và Start.

### 15P.4 và 15P.5 · Tên, mạng và liên kết

Khi mất phản hồi Create, Portainer tính thời điểm dò tên lần cuối theo độ trễ Docker và số lệnh còn cần thực hiện. Giữ tối đa năm lần Rename trong cửa sổ sửa tên 8 giây. Nếu chưa xác minh được chủ sở hữu tên, kiểm tra **Pending recoveries** và hai ID trước khi thao tác thủ công. Độ trễ cao hoặc thất thường có thể khiến container cũ vẫn dừng ở tên tạm.

Với container có mạng, Recreate kiểm tra tên và ID từng mạng gốc, danh tính và trần tài nguyên của bản mới trước Start và sau Start, trước khi xóa bản cũ. Nếu mạng sai sau Start, giữ bản cũ ở trạng thái dừng và chưa chuyển quyền truy cập hoặc webhook. Kiểm tra cả hai ID, khôi phục kết nối tới đúng ID mạng và xác nhận ứng dụng hoạt động trước khi dọn bản cũ. Không chạy đồng thời hai bản dùng chung dữ liệu. Xác nhận mạng của Docker không thay thế kiểm tra sức khỏe ứng dụng.

### 15P.6 · Điều kiện kiểm thử

Dùng lệnh ở 15N.6 trên daemon cách ly. Nhóm 15P gồm sáu ca bắt buộc kiểm tra thay đổi giới hạn RAM ngoài Portainer trước và sau kích hoạt, kiểm tra CPU bằng cgroup, rollback, Stop chậm, khởi động lại trước Stop và chuyển giao mạng. Ca bị bỏ qua cũng làm bước kiểm tra thất bại. Các trường hợp mất phản hồi, sai mạng, độ trễ bất đối xứng và luân phiên 144 ID được kiểm tra riêng bằng mô phỏng. Trước khi bật Hybrid trên host phục vụ, thử trên môi trường cách ly có cấu hình Agent và mạng tương ứng.

[Phase 16](MEMORY-PROTECTION.md) bổ sung hai ca Docker cho thứ tự dừng và service được bảo vệ khi tăng tải RAM. Workflow hiện xác minh cả tám ca. Để chạy thêm hai ca trên cùng daemon thử nghiệm, dùng lệnh sau.

```sh
PORTAINER_TEST_HYBRID_IMAGE=alpine:3.20 CGO_ENABLED=0 go test -mod=readonly -count=1 -timeout=10m -run '^TestHybridDocker(MemoryPriority|ProtectedPressure)$' -v ./api/docker/adaptive
```
