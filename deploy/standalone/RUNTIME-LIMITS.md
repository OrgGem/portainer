# Tự động giới hạn tài nguyên container

Admin vào **Settings → Container resource limits**, bật **Automatically limit containers**, nhập hạn mức rồi chọn **Save container limits**. Mặc định tính năng tắt. Có thể xem và sửa các mức đã lưu khi tắt. Các host dùng Static hoặc Hybrid vẫn sử dụng các mức này cùng phần dự phòng của host. Khi bật, có thể tiếp tục dùng Docker và file Compose không khai báo giới hạn.

Chính sách này áp dụng chung cho các môi trường **Docker Standalone Linux** qua Local hoặc Portainer Agent trên cùng Portainer Server. Mỗi Docker daemon có ngân sách riêng. Hai environment trỏ tới cùng daemon dùng chung ngân sách. Đây là chính sách cho ứng dụng khi chạy. [Compose build policy](BUILD-POLICY.md) quản lý tài nguyên trong lúc build riêng.

## Chọn giá trị

| Trường trong Settings | Mặc định | Ý nghĩa khi bật |
| --- | --- | --- |
| CPU per container | 20% | Phần trăm tổng CPU logic của host cho mỗi container |
| Host CPU budget | 80% | Tổng hạn mức CPU được cấp bởi chính sách trên một daemon |
| Memory per container | 10% | Phần trăm tổng RAM của host cho mỗi container |
| Host memory budget | 80% | Tổng hạn mức RAM được cấp bởi chính sách trên một daemon |
| Writable layer per container | 0 | Dung lượng ghi riêng của một container, 64–1.048.576 MiB nếu bật |
| Host disk budget | 0 | Tổng quota các lớp ghi được cấp, tối đa 16.777.216 MiB. Cần bật quota từng container trước |
| Size per log file | 0 | 1–1.024 MiB mỗi file với Docker log driver `json-file` hoặc `local`. Tối đa ba file mỗi container |

Mỗi giá trị phần trăm nhận số nguyên từ 1 đến 100. Ngân sách host phải đủ cho ít nhất một container. Các trường disk và log dùng 0 để giữ nguyên cấu hình Docker. Nếu Docker chạy bên trong máy ảo, Portainer lấy dung lượng CPU và RAM mà Docker báo cho máy ảo đó.

Trên máy 8 CPU, 16 GiB RAM, mức mặc định khi bật cho phép tối đa 1,6 CPU và khoảng 1,6 GiB RAM mỗi container. Bốn container dùng hết ngân sách CPU 6,4 CPU. Yêu cầu tạo container thứ năm với cùng hạn mức sẽ bị từ chối dù CPU thực tế đang rảnh. Với tám replica giống nhau, có thể giảm CPU mỗi container xuống 10% nếu ứng dụng chạy tốt ở mức đó. Hãy dựa vào [Monitoring](METRICS.md) để chọn ngưỡng phù hợp với từng workload, nhất là database.

Để hạn chế dung lượng log trên máy không hỗ trợ quota lớp ghi, giữ cả hai ô quota ở 0 và đặt **Size per log file** bằng 20. Khi đó mỗi container dùng driver tương thích lưu tối đa ba file, mỗi file xoay vòng ở khoảng 20 MiB. Các file ứng dụng ghi vào volume, bind mount, archive Vector và dữ liệu image/cache cần chính sách dung lượng và retention riêng.

## Khi tạo hoặc triển khai

- Portainer tính hạn mức trước khi tạo container, recreate hoặc chạy Compose `up`, kể cả triển khai Git. Không cần sửa file Compose. Một service có ba replica được tính ba lần. Hạn mức đã khai báo thấp hơn được giữ lại, hạn mức cao hơn bị hạ về trần. Nếu RAM đặt trước (`mem_reservation`) vượt trần thì phải điều chỉnh trước khi chạy.
- Docker giới hạn CPU qua cgroup và có thể ngắt tiến trình vượt RAM. Khi host hỗ trợ giới hạn swap, RAM và RAM cộng swap được đặt bằng nhau. Máy thiếu hỗ trợ giới hạn CPU hoặc RAM sẽ từ chối yêu cầu áp dụng. Với quota lớp ghi, cần storage driver phù hợp như `overlay2` trên XFS có project quota, `btrfs` hoặc `zfs`. Docker kiểm tra điều kiện filesystem thực tế lúc tạo lớp ghi.
- Portainer kiểm tra tổng **hạn mức đã cấp**. Dữ liệu được lưu trên label `io.portainer.runtime.allocation.v1` theo thứ tự nanoCPU, byte RAM và byte quota lớp ghi. Ngừng container vẫn giữ phần đã cấp để container có thể khởi động lại. Xóa container sẽ giải phóng phần này ở lần kiểm tra tiếp theo. Khi thay thế service, chỉ phần được thay thế hoặc bị xóa theo tùy chọn prune mới được tính lại.
- Với container đã được cấp tài nguyên, có thể giảm giới hạn trực tiếp. Muốn thay đổi phần đã cấp thì recreate hoặc redeploy. Tắt chính sách chỉ ngừng tự cấp cho container mới. Docker vẫn giữ giới hạn hiện có. Nếu cần gỡ giới hạn, hãy kiểm tra cấu hình khi tạo lại container.
- Khi thiếu ngân sách, thao tác tạo trực tiếp trả HTTP 409. Compose báo lỗi kèm tên service trước bước `up`. Hãy giảm hạn mức, giảm replica, dọn container đã dừng nếu không còn cần hoặc tăng ngân sách. Không tự động dừng các ứng dụng khác.

## Cập nhật an toàn

- Portainer kiểm tra cấu hình CPU thực tế từ cả quota lẫn period của Docker. Nếu chỉ đổi một trường, trường còn lại được xác định theo cấu hình đang có. Khi Static hoặc Hybrid nhận quản lý container cũ, cập nhật thủ công không được tăng quá hạn mức hiện tại. Nếu trước đó CPU không giới hạn, đặt CPU tối đa trong rule nhận quản lý và chờ lượt đo mới trước khi áp trần hữu hạn đầu tiên. Muốn tăng ngân sách, hãy tạo lại container với mức mới.
- Với API tạo và cập nhật container qua Docker proxy, phần cấu hình JSON tối đa 8 MiB và 128 cấp lồng. Tên trường cấu hình Docker phải duy nhất trong từng object khi so sánh không phân biệt hoa thường. Các khóa dữ liệu như tên label, đường dẫn volume và tên network phân biệt hoa thường. Ví dụ `/data` và `/Data` có thể cùng tồn tại. Mọi khóa trùng hoàn toàn đều bị từ chối. Quy tắc này không giới hạn dung lượng upload image hay build context.
- Xem [kiểm soát cấp phát theo host](ADAPTIVE-RESOURCES.md#15d--kiểm-soát-cấp-phát) để biết cách giữ chỗ khi triển khai đồng thời và tính phần RAM tăng thêm lúc thay thế.

## Phạm vi bảo vệ

Container đã có trước khi bật vẫn chạy như cũ và chưa chiếm ngân sách quản lý cho đến khi tạo lại qua Portainer. Nên kiểm tra các ứng dụng này trước khi đặt ngân sách, sau đó chuyển từng stack trong cửa sổ bảo trì. Các container tạo bằng Docker CLI bên ngoài, thay đổi ngoài Portainer, tiến trình hệ điều hành, các helper nội bộ và build có thể dùng thêm tài nguyên. Chừa phần dự phòng cho chúng. Việc kiểm tra nằm trong một Portainer Server, không đồng bộ khóa giữa nhiều Server độc lập.

Ngân sách disk tính theo quota khai báo của lớp ghi, không đo dung lượng trống, IOPS hoặc giới hạn volume. Chế độ Inherit dùng ngân sách tĩnh. Để quan sát và điều chỉnh theo tải, xem [Bảo vệ tài nguyên Docker host](ADAPTIVE-RESOURCES.md). Chính sách không quản lý Swarm, Kubernetes, Podman, Edge hoặc Windows containers.
